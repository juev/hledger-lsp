package server

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/shopspring/decimal"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"

	"github.com/juev/hledger-lsp/internal/analyzer"
	"github.com/juev/hledger-lsp/internal/ast"
	"github.com/juev/hledger-lsp/internal/formatter"
	"github.com/juev/hledger-lsp/internal/include"
	"github.com/juev/hledger-lsp/internal/lsputil"
)

// InlayHint returns amount inference and optional balance and cost facts for a
// journal document. Semantic facts are cached per exact document content; LSP
// ranges and settings are applied for each request.
func (s *Server) InlayHint(ctx context.Context, params *protocol.InlayHintParams) ([]protocol.InlayHint, error) {
	if params == nil {
		return nil, nil
	}
	s.awaitInitialConfiguration(ctx)
	settings := s.getSettings()
	if !settings.Features.InlayHints {
		return nil, nil
	}
	content, ok := s.getJournalDoc(params.TextDocument.URI)
	if !ok {
		return nil, nil
	}

	path := uriToPath(params.TextDocument.URI)
	readings := s.occurrenceReadings(params.TextDocument.URI, content)
	primaryEffects := s.cachedPostingEffects(params.TextDocument.URI, content)

	// Replaying the balances walks the whole include tree, so it runs only when
	// the result will be read, and is reused until the document or its tree moves.
	// A balance depends on where in the journal the file sits, so every inclusion
	// of the file has its own, not one per include context. The amounts of a
	// transaction with a balance assignment depend on it too.
	var occurrences []balanceOccurrence
	if settings.InlayHints.RunningBalances || (settings.InlayHints.InferredAmounts && hasBalanceAssignment(readings)) {
		occurrences = s.balanceOccurrences(params.TextDocument.URI, content, path)
	}

	mapper := lsputil.NewPositionMapper(content)
	lines := splitLines(content)
	alignment := s.lazyDocumentAlignment(params.TextDocument.URI, readings[0].journal, content, settings.Formatting)
	hints := make([]protocol.InlayHint, 0)
	// The amounts the balance assignments of a transaction move line up the way
	// `hledger print -x` writes them: on their decimal points, with their `=` in
	// one column. A transaction whose only amounts are hints has nothing written
	// for an elided amount to line up with but those amounts. None is placed
	// until all are known: the assignments' hints, kept by the offset their
	// transaction starts at, and the elided amounts waiting for them.
	type assignedHint struct {
		// hint is the index of the assignment's hint, or -1 outside the range.
		hint int
		// start is the display column the hint is drawn at, decimal the column
		// of its decimal mark, and width the width of its label, all unpadded.
		start, decimal, width int
	}
	assignedHints := make(map[int][]assignedHint)
	type waitingHint struct {
		hint, padding, transaction int
		// least is the leftmost decimal column the amount can take while keeping
		// its gap after the account, or -1 when the line cannot be lined up.
		least   int
		realign func(column int) (padding int, aligned bool)
	}
	var waiting []waitingHint
	// lineUpWaiting puts each transaction's assignment hints and elided amounts
	// on one decimal column, pads the assignment hints so their `=` line up, and
	// returns the hints. The column is the furthest right of the assignments'
	// and the leftmost each elided amount can reach: a negative amount after a
	// longer account cannot reach far left, and the assignments' hints move
	// right to meet it.
	lineUpWaiting := func() []protocol.InlayHint {
		columns := make(map[int]int)
		for transaction, assigned := range assignedHints {
			for _, a := range assigned {
				columns[transaction] = max(columns[transaction], a.decimal)
			}
		}
		for _, w := range waiting {
			if _, ok := columns[w.transaction]; ok {
				columns[w.transaction] = max(columns[w.transaction], w.least)
			}
		}
		for transaction, assigned := range assignedHints {
			column := columns[transaction]
			equals := 0
			for _, a := range assigned {
				equals = max(equals, a.start+column-a.decimal+a.width)
			}
			for _, a := range assigned {
				if a.hint < 0 {
					continue
				}
				left := column - a.decimal
				right := equals - (a.start + left + a.width)
				hint := &hints[a.hint]
				hint.Label = protocol.String(strings.Repeat(" ", left) + fmt.Sprint(hint.Label) + strings.Repeat(" ", right))
			}
		}
		for _, w := range waiting {
			column, ok := columns[w.transaction]
			if !ok {
				continue
			}
			padding, aligned := w.realign(column)
			label := fmt.Sprint(hints[w.hint].Label)
			hints[w.hint].Label = protocol.String(strings.Repeat(" ", padding) + label[w.padding:])
			hints[w.hint].PaddingLeft = boolPtr(!aligned)
		}
		return hints
	}
	emit := func(transaction *ast.Transaction, posting *ast.Posting, effectAt func(reading int) (analyzer.PostingEffect, bool), balanceAt, assignedAt, movedAt func(occurrence int) map[string]decimal.Decimal) {
		offset := posting.Range.Start.Offset
		if settings.InlayHints.InferredAmounts {
			// A posting of a transaction with a balance assignment has the amount
			// the replay gave it, since the transaction alone cannot tell it.
			// A reading that infers zero shows no hint of its own, but when
			// another reading infers an amount, the zero is one of the values,
			// so the amount is not taken to hold in every inclusion.
			var values, zeros []hintValue
			// The first value is the one lined up; the others follow it.
			var firstAmounts map[string]decimal.Decimal
			var firstFormats map[string]formatter.CommodityFormat
			addValue := func(amounts map[string]decimal.Decimal, formats map[string]formatter.CommodityFormat, refs []occurrenceRef) {
				if firstAmounts == nil {
					firstAmounts, firstFormats = amounts, formats
				}
				values = addHintValue(values, formatAmounts(amounts, formats), refs)
			}
			assigned := false
			for index, occurrence := range occurrences {
				raw := assignedAt(index)
				amounts, ok := assignedFor(posting, raw)
				assigned = assigned || ok
				switch {
				case ok && len(amounts) > 0:
					addValue(amounts, occurrence.formatsAt(offset), []occurrenceRef{occurrence.ref})
				case ok:
					zeros = addHintValue(zeros, zeroAmounts(raw, occurrence.formatsAt(offset)), []occurrenceRef{occurrence.ref})
				}
			}
			if !assigned {
				for index := range readings {
					effect, ok := effectAt(index)
					switch {
					case ok && len(effect.InferredAmounts) > 0:
						addValue(effect.InferredAmounts, readings[index].formatsAt(offset), readings[index].includedFrom)
					case ok && effect.InferredZero != nil:
						zeros = addHintValue(zeros, zeroAmounts(effect.InferredZero, readings[index].formatsAt(offset)), readings[index].includedFrom)
					}
				}
			}
			if len(values) > 0 {
				for _, zero := range zeros {
					values = addHintValue(values, zero.text, zero.refs)
				}
			}
			if len(values) > 0 && posting.BalanceAssertion != nil {
				// The amount an assignment moves is written where the amount would
				// be, just before the assignment, with the space `hledger print -x`
				// leaves before its `=`: `account  5 USD = 100 USD`. Without it the
				// `=` sits a column left of those on the other lines.
				hint := valuedHint(mapper.ByteToLSP(posting.BalanceAssertion.Range.Start.Offset), "", values)
				hint.PaddingLeft = nil
				hint.PaddingRight = boolPtr(true)
				index := -1
				if positionInProtocolRange(hint.Position, params.Range) {
					index = len(hints)
					hints = append(hints, hint)
				}
				if start, ok := hintStartColumn(lines, posting.BalanceAssertion.Range.Start); ok {
					key := transaction.Range.Start.Offset
					assignedHints[key] = append(assignedHints[key], assignedHint{
						hint:    index,
						start:   start,
						decimal: start + amountIntegerWidth(values[0].text, labelDecimalMark(firstAmounts, firstFormats)),
						width:   formatter.DisplayWidth(fmt.Sprint(hint.Label)),
					})
				}
			} else if len(values) > 0 {
				// Anchored past the end of the line rather than after the account
				// name: an inlay hint takes up room in the rendered line, so a hint
				// placed mid-line pushes the alignment padding — and the cursor
				// waiting at the amount column — to the right.
				//
				// The label is the bare amount: a leading "=" would read as a balance
				// assertion, which this is not.
				accountEnd := mapper.ByteToLSP(posting.Account.Range.End.Offset)
				label := values[0].text
				gapTo := func(column int, known bool) func(writtenEnd int) int {
					return func(writtenEnd int) int {
						if known {
							prefix := amountIntegerWidth(label, labelDecimalMark(firstAmounts, firstFormats))
							return max(column-prefix-writtenEnd, minHintGap)
						}
						return amountSpacesFromAlignment(writtenEnd, label, alignment(), settings.Formatting)
					}
				}
				byTransaction := settings.InlayHints.InferredAmountAlignment == inferredAlignTransaction
				column, known := 0, false
				if byTransaction {
					column, known = transactionDecimalColumn(lines, transaction)
				}
				padding, aligned := inferredHintPadding(lines, posting, gapTo(column, known))
				hint := valuedHint(mapper.LineEndPosition(int(accountEnd.Line)), strings.Repeat(" ", padding), values)
				hint.PaddingLeft = boolPtr(!aligned)
				if positionInProtocolRange(hint.Position, params.Range) {
					index := len(hints)
					hints = append(hints, hint)
					if byTransaction && !known && hasAssignment(transaction) {
						least := -1
						if _, ok := inferredHintPadding(lines, posting, func(writtenEnd int) int {
							least = writtenEnd + minHintGap + amountIntegerWidth(label, labelDecimalMark(firstAmounts, firstFormats))
							return minHintGap
						}); !ok {
							least = -1
						}
						waiting = append(waiting, waitingHint{index, padding, transaction.Range.Start.Offset, least, func(column int) (int, bool) {
							return inferredHintPadding(lines, posting, gapTo(column, true))
						}})
					}
				}
			}
		}
		if settings.InlayHints.CostExpansion && posting.Cost != nil {
			var values []hintValue
			for index := range readings {
				if effect, ok := effectAt(index); ok && len(effect.CostContribution) > 0 {
					values = addHintValue(values, formatAmounts(effect.CostContribution, readings[index].formatsAt(offset)), readings[index].includedFrom)
				}
			}
			if len(values) > 0 {
				hints = appendHintInRange(hints, params.Range, valuedHint(mapper.ByteToLSP(posting.Cost.Range.End.Offset), "cost: ", values))
			}
		}
		var values []hintValue
		for index, occurrence := range occurrences {
			if !settings.InlayHints.RunningBalances {
				break
			}
			if amounts := balanceAt(index); len(amounts) > 0 {
				transacted := transactedCommodities(posting, movedAt(index))
				values = addHintValue(values, formatAmounts(shownBalance(amounts, transacted), occurrence.formatsAt(offset)), []occurrenceRef{occurrence.ref})
			}
		}
		if len(values) > 0 {
			hints = appendHintInRange(hints, params.Range, valuedHint(mapper.ByteToLSP(posting.Range.End.Offset), "balance: ", values))
		}
	}

	if len(readings) == 1 {
		// The document is read one way: walk its effects directly, and only the
		// postings the client asked about.
		for _, effect := range primaryEffects {
			posting := effectPosting(readings[0].journal, effect)
			// Commodity formats are rebuilt per posting, so a posting the client
			// did not ask about must not reach them.
			if posting == nil || !postingTouchesRange(mapper, posting, params.Range) {
				continue
			}
			ref := analyzer.PostingRef{TransactionIndex: effect.TransactionIndex, PostingIndex: effect.PostingIndex}
			emit(&readings[0].journal.Transactions[effect.TransactionIndex], posting, func(int) (analyzer.PostingEffect, bool) { return effect, true },
				func(occurrence int) map[string]decimal.Decimal { return occurrences[occurrence].replay.Balances[ref] },
				func(occurrence int) map[string]decimal.Decimal { return occurrences[occurrence].replay.Assigned[ref] },
				func(occurrence int) map[string]decimal.Decimal { return occurrences[occurrence].replay.Moved[ref] })
		}
		return lineUpWaiting(), nil
	}

	// Several readings parse the same text, but a context can drop or keep a
	// posting that another does not, so the postings of different readings are
	// matched by where they are written, never by their position in the journal.
	// The balances of an inclusion are matched the same way.
	located := make([]map[int]locatedEffect, len(readings))
	var offsets []int
	known := make(map[int]*ast.Posting)
	// Any reading's transaction serves: only where its amounts are written is read.
	knownTransactions := make(map[int]*ast.Transaction)
	for index := range readings {
		if readings[index].other == nil {
			located[index] = locateEffects(readings[index].journal, primaryEffects)
		} else {
			located[index] = readings[index].other.locatedEffects()
		}
		for offset, entry := range located[index] {
			if _, seen := known[offset]; !seen {
				known[offset] = entry.posting
				knownTransactions[offset] = &readings[index].journal.Transactions[entry.effect.TransactionIndex]
				offsets = append(offsets, offset)
			}
		}
	}
	slices.Sort(offsets)
	replaysByOffset := make([]offsetReplay, len(occurrences))
	for index, occurrence := range occurrences {
		replaysByOffset[index] = s.replayByOffset(params.TextDocument.URI, content, occurrence)
	}
	for _, offset := range offsets {
		posting := known[offset]
		if !postingTouchesRange(mapper, posting, params.Range) {
			continue
		}
		emit(knownTransactions[offset], posting, func(index int) (analyzer.PostingEffect, bool) {
			entry, ok := located[index][offset]
			return entry.effect, ok
		}, func(occurrence int) map[string]decimal.Decimal { return replaysByOffset[occurrence].balances[offset] },
			func(occurrence int) map[string]decimal.Decimal { return replaysByOffset[occurrence].assigned[offset] },
			func(occurrence int) map[string]decimal.Decimal { return replaysByOffset[occurrence].moved[offset] })
	}
	return lineUpWaiting(), nil
}

// shownBalance leaves out the commodities a running balance holds none of. A
// balance that is zero in every commodity shows a zero in the commodities the
// posting moves instead, so the hint still says the account is empty.
func shownBalance(amounts map[string]decimal.Decimal, transacted []string) map[string]decimal.Decimal {
	shown := make(map[string]decimal.Decimal, len(amounts))
	for commodity, quantity := range amounts {
		if !quantity.IsZero() {
			shown[commodity] = quantity
		}
	}
	if len(shown) > 0 {
		return shown
	}
	for _, commodity := range transacted {
		if _, held := amounts[commodity]; held {
			shown[commodity] = decimal.Zero
		}
	}
	if len(shown) == 0 {
		return amounts
	}
	return shown
}

// transactedCommodities returns the commodities a posting moves in one replay of
// the journal, since an inclusion can read its amount in another commodity. An
// elided posting leaves out the commodities it balances to zero, as an inferred
// amount does.
func transactedCommodities(posting *ast.Posting, moved map[string]decimal.Decimal) []string {
	commodities := make([]string, 0, len(moved))
	for commodity, quantity := range moved {
		if posting.Amount != nil || posting.BalanceAssertion != nil || !quantity.IsZero() {
			commodities = append(commodities, commodity)
		}
	}
	return commodities
}

// hasBalanceAssignment reports whether any reading of the document has a
// transaction with a balance assignment.
func hasBalanceAssignment(readings []occurrenceReading) bool {
	for index := range readings {
		for transaction := range readings[index].journal.Transactions {
			if analyzer.HasBalanceAssignment(&readings[index].journal.Transactions[transaction]) {
				return true
			}
		}
	}
	return false
}

// assignedFor returns the amount a replay gave a posting of a transaction with a
// balance assignment, and whether it gave one. An elided posting leaves out the
// commodities it balances to zero, as an inferred amount does; the assignment
// itself keeps a zero, since moving nothing is what it did.
func assignedFor(posting *ast.Posting, amounts map[string]decimal.Decimal) (map[string]decimal.Decimal, bool) {
	if amounts == nil {
		return nil, false
	}
	if posting.BalanceAssertion != nil {
		return amounts, true
	}
	nonZero := make(map[string]decimal.Decimal, len(amounts))
	for commodity, quantity := range amounts {
		if !quantity.IsZero() {
			nonZero[commodity] = quantity
		}
	}
	return nonZero, true
}

// zeroAmounts writes an amount of zero in the commodities it has, or a bare 0
// when it has none.
func zeroAmounts(amounts map[string]decimal.Decimal, formats map[string]formatter.CommodityFormat) string {
	if len(amounts) == 0 {
		return "0"
	}
	return formatAmounts(amounts, formats)
}

// locatedEffect is a posting effect with the posting it belongs to.
type locatedEffect struct {
	posting *ast.Posting
	effect  analyzer.PostingEffect
}

// locateEffects keys the effects of a journal by the offset their posting starts at.
func locateEffects(journal *ast.Journal, effects []analyzer.PostingEffect) map[int]locatedEffect {
	located := make(map[int]locatedEffect, len(effects))
	for _, effect := range effects {
		if posting := effectPosting(journal, effect); posting != nil {
			located[posting.Range.Start.Offset] = locatedEffect{posting, effect}
		}
	}
	return located
}

// replayByOffset keys the replay of an inclusion by the offset each posting
// starts at in the inclusion's own journal, reusing the result until the
// document or its tree moves.
func (s *Server) replayByOffset(docURI uri.URI, content string, occurrence balanceOccurrence) offsetReplay {
	doc := s.cachedParse(docURI, content)
	key := readingKey{tree: occurrence.ref.tree, id: occurrence.ref.occurrence.ID}

	doc.runningMu.Lock()
	defer doc.runningMu.Unlock()
	if byOffset, ok := doc.runningOffsets[key]; ok {
		return byOffset
	}
	journal := occurrence.ref.occurrence.Journal
	keyed := func(byRef map[analyzer.PostingRef]map[string]decimal.Decimal) map[int]map[string]decimal.Decimal {
		result := make(map[int]map[string]decimal.Decimal, len(byRef))
		for ref, amounts := range byRef {
			if journal == nil || ref.TransactionIndex >= len(journal.Transactions) || ref.PostingIndex >= len(journal.Transactions[ref.TransactionIndex].Postings) {
				continue
			}
			result[journal.Transactions[ref.TransactionIndex].Postings[ref.PostingIndex].Range.Start.Offset] = amounts
		}
		return result
	}
	byOffset := offsetReplay{balances: keyed(occurrence.replay.Balances), assigned: keyed(occurrence.replay.Assigned), moved: keyed(occurrence.replay.Moved)}
	if doc.runningOffsets == nil {
		doc.runningOffsets = make(map[readingKey]offsetReplay)
	}
	doc.runningOffsets[key] = byOffset
	return byOffset
}

// effectPosting returns the posting an effect belongs to, or nil when the effect
// no longer matches the journal.
func effectPosting(journal *ast.Journal, effect analyzer.PostingEffect) *ast.Posting {
	if effect.TransactionIndex >= len(journal.Transactions) {
		return nil
	}
	transaction := &journal.Transactions[effect.TransactionIndex]
	if effect.PostingIndex >= len(transaction.Postings) {
		return nil
	}
	return &transaction.Postings[effect.PostingIndex]
}

// balanceOccurrence is one inclusion of the document with its replayed balances.
type balanceOccurrence struct {
	ref       occurrenceRef
	replay    analyzer.Replay
	formatsAt func(offset int) map[string]formatter.CommodityFormat
}

// balanceOccurrences replays the journal once per inclusion of the document, in
// every include tree that owns it. A document that no tree owns has none, unless
// the server has no workspace at all, in which case it is replayed on its own.
func (s *Server) balanceOccurrences(docURI uri.URI, content, path string) []balanceOccurrence {
	used := make(map[readingKey]bool)
	defer func() { s.keepRunningBalances(docURI, content, used) }()

	if s.workspace == nil {
		used[readingKey{}] = true
		return []balanceOccurrence{{
			replay: s.cachedReplay(docURI, content, nil, 0),
			// The same formats as the inferred amount of the line, so the two hints
			// of one posting are written alike.
			formatsAt: func(offset int) map[string]formatter.CommodityFormat {
				journal, _ := s.cachedJournal(docURI, content)
				return s.commodityFormatsAt(docURI, journal, offset)
			},
		}}
	}

	var result []balanceOccurrence
	for _, tree := range s.workspace.GetIncludeTreesForFile(path) {
		if tree.Resolved == nil {
			continue
		}
		resolved := tree.Resolved
		occurrences := resolved.OccurrencesForCanonical(path)
		ids := make([]include.OccurrenceID, len(occurrences))
		for index, occurrence := range occurrences {
			ids[index] = occurrence.ID
			used[readingKey{tree: resolved, id: occurrence.ID}] = true
		}
		replays := s.cachedReplaysOf(docURI, content, resolved, ids)
		for _, occurrence := range occurrences {
			result = append(result, balanceOccurrence{
				ref:       occurrenceRef{resolved, occurrence},
				replay:    replays[occurrence.ID],
				formatsAt: resolved.FormatsAtFunc(occurrence.ID),
			})
		}
	}
	return result
}

// hintValue is one value a hint can show, with the inclusions that give it.
type hintValue struct {
	text string
	refs []occurrenceRef
}

// addHintValue records value for the inclusions, merging equal values. The
// inclusions are named only when a tooltip is built.
func addHintValue(values []hintValue, text string, refs []occurrenceRef) []hintValue {
	for index := range values {
		if values[index].text == text {
			values[index].refs = append(values[index].refs, refs...)
			return values
		}
	}
	return append(values, hintValue{text: text, refs: slices.Clone(refs)})
}

// maxHintValues is how many distinct values a hint shows before it elides the
// rest; the tooltip lists all of them.
const maxHintValues = 3

// valuedHint builds a hint with prefix and the values joined by " | ". A single
// value is the whole label and has no tooltip, which is how every hint of a file
// read one way looks. With several, the tooltip names the includes behind each.
func valuedHint(position protocol.Position, prefix string, values []hintValue) protocol.InlayHint {
	hint := protocol.InlayHint{
		Position:    position,
		Kind:        protocol.InlayHintKindType,
		PaddingLeft: boolPtr(true),
	}
	if len(values) == 1 {
		hint.Label = protocol.String(prefix + values[0].text)
		return hint
	}

	shown := make([]string, 0, maxHintValues+1)
	for index, value := range values {
		if index == maxHintValues {
			shown = append(shown, "…")
			break
		}
		shown = append(shown, value.text)
	}
	hint.Label = protocol.String(prefix + strings.Join(shown, " | "))

	lines := make([]string, 0, len(values))
	for _, value := range values {
		line := value.text
		if labels := labelsOf(value.refs); len(labels) > 0 {
			line += " (when included from " + strings.Join(labels, ", ") + ")"
		} else {
			line += " (when this file is the journal root)"
		}
		lines = append(lines, line)
	}
	hint.Tooltip = protocol.String(strings.Join(lines, "\n"))
	return hint
}

// journalTransactions presents a lone journal the way a resolved one would.
func journalTransactions(journal *ast.Journal) []include.SourcedTransaction {
	sourced := make([]include.SourcedTransaction, len(journal.Transactions))
	for i := range journal.Transactions {
		sourced[i] = include.SourcedTransaction{Index: i, Transaction: journal.Transactions[i]}
	}
	return sourced
}

// hasAssignment reports whether a posting of transaction assigns its balance.
func hasAssignment(transaction *ast.Transaction) bool {
	for i := range transaction.Postings {
		if transaction.Postings[i].Amount == nil && transaction.Postings[i].BalanceAssertion != nil {
			return true
		}
	}
	return false
}

// hintStartColumn returns the display column a hint drawn at position starts at.
func hintStartColumn(lines []string, position ast.Position) (int, bool) {
	lineIndex := position.Line - 1
	if lineIndex < 0 || lineIndex >= len(lines) {
		return 0, false
	}
	line := strings.TrimSuffix(lines[lineIndex], "\r")
	start := lsputil.UTF16OffsetToByteOffset(line, lsputil.RuneOffsetToUTF16Offset(line, position.Column-1))
	if start < 0 || start > len(line) {
		return 0, false
	}
	return formatter.DisplayWidthInLine(line, start, formatter.DefaultTabSize), true
}

// minHintGap is the separation hledger requires between account and amount.
const minHintGap = 2

// inferredHintPadding returns how many spaces after the end of posting's line
// put an amount gap cells past the account, where gap receives the display column
// the account ends at. A hint can only sit where text exists, so the distance has
// to be carried by the label.
//
// ok is false when the column cannot be reached: the line already runs past it,
// or holds something other than the account, such as a comment.
func inferredHintPadding(lines []string, posting *ast.Posting, gap func(writtenEnd int) int) (padding int, ok bool) {
	lineIndex := posting.Account.Range.End.Line - 1
	if lineIndex < 0 || lineIndex >= len(lines) {
		return 0, false
	}
	line := strings.TrimSuffix(lines[lineIndex], "\r")
	written := strings.TrimRight(line, " \t")

	accountEnd := lsputil.UTF16OffsetToByteOffset(line, lsputil.RuneOffsetToUTF16Offset(line, posting.Account.Range.End.Column-1))
	if accountEnd < 0 || accountEnd > len(written) || strings.Trim(written[accountEnd:], "])") != "" {
		return 0, false
	}

	writtenEnd := formatter.DisplayWidthInLine(line, len(written), formatter.DefaultTabSize)
	lineEnd := formatter.DisplayWidthInLine(line, len(line), formatter.DefaultTabSize)
	padding = writtenEnd + gap(writtenEnd) - lineEnd
	if padding < 0 {
		return 0, false
	}
	return padding, true
}

// transactionDecimalColumn returns the display column of the decimal point of the
// first amount written in transaction: where its integer part ends, for an amount
// with no decimal point. Journals line decimal points up within a transaction
// even where nothing lines up across the file.
func transactionDecimalColumn(lines []string, transaction *ast.Transaction) (int, bool) {
	for i := range transaction.Postings {
		amount := transaction.Postings[i].Amount
		if amount == nil || amount.RawQuantity == "" {
			continue
		}
		lineIndex := amount.Range.Start.Line - 1
		if lineIndex < 0 || lineIndex >= len(lines) {
			continue
		}
		line := strings.TrimSuffix(lines[lineIndex], "\r")
		start := lsputil.UTF16OffsetToByteOffset(line, lsputil.RuneOffsetToUTF16Offset(line, amount.Range.Start.Column-1))
		if start < 0 || start > len(line) {
			continue
		}
		// The sign is part of the raw text but can sit apart from the digits: -$5.
		integerPart := strings.TrimLeft(amount.RawQuantity, "+-")
		offset := strings.Index(line[start:], integerPart)
		if offset < 0 {
			continue
		}
		if amount.Quantity.Exponent() < 0 {
			integerPart = integerPart[:strings.LastIndexFunc(integerPart, func(r rune) bool { return !unicode.IsDigit(r) })]
		}
		return formatter.DisplayWidthInLine(line, start+offset+len(integerPart), formatter.DefaultTabSize), true
	}
	return 0, false
}

// labelDecimalMark returns the decimal mark of the first amount formatAmounts
// writes for amounts.
func labelDecimalMark(amounts map[string]decimal.Decimal, formats map[string]formatter.CommodityFormat) rune {
	commodities := slices.Sorted(maps.Keys(amounts))
	if len(commodities) > 0 {
		if format, ok := formats[commodities[0]]; ok && format.DecimalMark != 0 {
			return format.DecimalMark
		}
	}
	return '.'
}

// amountIntegerWidth returns the display width of text up to the decimal mark of
// its first number, or to the end of that number when it has none.
func amountIntegerWidth(text string, mark rune) int {
	start := strings.IndexFunc(text, unicode.IsDigit)
	if start < 0 {
		return formatter.DisplayWidth(text)
	}
	number := text[start:]
	if end := strings.IndexFunc(number, func(r rune) bool {
		return !unicode.IsDigit(r) && r != '.' && r != ','
	}); end >= 0 {
		number = number[:end]
	}
	if decimalMark := strings.LastIndexByte(number, byte(mark)); decimalMark >= 0 {
		number = number[:decimalMark]
	}
	return formatter.DisplayWidth(text[:start+len(number)])
}

func appendHintInRange(hints []protocol.InlayHint, requestRange protocol.Range, hint protocol.InlayHint) []protocol.InlayHint {
	if positionInProtocolRange(hint.Position, requestRange) {
		return append(hints, hint)
	}
	return hints
}

// postingTouchesRange reports whether any line of posting lies in rng. Every hint
// for a posting sits on one of its lines, so this only ever discards postings
// that could not produce a visible hint.
func postingTouchesRange(mapper *lsputil.PositionMapper, posting *ast.Posting, rng protocol.Range) bool {
	first := mapper.ByteToLSP(posting.Range.Start.Offset).Line
	last := mapper.ByteToLSP(posting.Range.End.Offset).Line
	return last >= rng.Start.Line && first <= rng.End.Line
}

func positionInProtocolRange(position protocol.Position, rng protocol.Range) bool {
	if position.Line < rng.Start.Line || position.Line > rng.End.Line {
		return false
	}
	if position.Line == rng.Start.Line && position.Character < rng.Start.Character {
		return false
	}
	return position.Line != rng.End.Line || position.Character < rng.End.Character
}

// commodityFormatsAt returns the formats in effect at offset in the document:
// those of its include tree, or its own directives when it has none.
func (s *Server) commodityFormatsAt(docURI uri.URI, journal *ast.Journal, offset int) map[string]formatter.CommodityFormat {
	if resolved := s.getWorkspaceResolved(docURI); resolved != nil {
		if id := firstOccurrenceIDForPath(resolved, uriToPath(docURI)); id != 0 {
			return resolved.FormatsAt(id, offset)
		}
	}
	return localCommodityFormatsAt(journal, offset)
}

func localCommodityFormatsAt(journal *ast.Journal, offset int) map[string]formatter.CommodityFormat {
	directives := make([]ast.Directive, 0, len(journal.Directives))
	for _, directive := range journal.Directives {
		if directive.GetRange().Start.Offset <= offset {
			directives = append(directives, directive)
		}
	}
	return formatter.ExtractCommodityFormats(directives)
}

func formatAmounts(amounts map[string]decimal.Decimal, formats map[string]formatter.CommodityFormat) string {
	commodities := make([]string, 0, len(amounts))
	for commodity := range amounts {
		commodities = append(commodities, commodity)
	}
	sort.Strings(commodities)
	formatted := make([]string, 0, len(commodities))
	for _, commodity := range commodities {
		formatted = append(formatted, formatter.FormatBalance(amounts[commodity], commodity, formats))
	}
	return strings.Join(formatted, ", ")
}
