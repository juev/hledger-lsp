package server

import (
	"context"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"

	"github.com/juev/hledger-lsp/internal/analyzer"
	"github.com/juev/hledger-lsp/internal/ast"
	"github.com/juev/hledger-lsp/internal/formatter"
)

// dateRegex matches transaction dates:
// - Full: YYYY-MM-DD, YYYY/MM/DD, YYYY.MM.DD (with or without leading zeros)
// - Short: MM-DD, M-D (year inferred from context)
// - Secondary date after = is handled separately by space detection
var dateRegex = regexp.MustCompile(`^(\d{4}[-/\.])?\d{1,2}[-/\.]\d{1,2}`)

type cachedPayeeTemplates struct {
	content   string
	templates map[string][]analyzer.PostingTemplate
}

func (s *Server) InlineCompletion(_ context.Context, params *protocol.InlineCompletionParams) (protocol.InlineCompletionResult, error) {
	content, ok := s.getJournalDoc(params.TextDocument.URI)
	if !ok {
		return emptyInlineCompletionList(), nil
	}

	settings := s.getSettings()
	if !settings.Features.InlineCompletion {
		return emptyInlineCompletionList(), nil
	}

	lines := strings.Split(content, "\n")
	lineNum := int(params.Position.Line)

	if lineNum >= len(lines) || strings.TrimSpace(lines[lineNum]) != "" {
		return emptyInlineCompletionList(), nil
	}

	if lineNum == 0 {
		return emptyInlineCompletionList(), nil
	}

	prevLine := lines[lineNum-1]
	if !isTransactionHeaderLine(prevLine) {
		return emptyInlineCompletionList(), nil
	}

	payee := extractPayeeFromHeader(prevLine)
	if payee == "" {
		return emptyInlineCompletionList(), nil
	}

	templates := s.getPayeeTemplates(params.TextDocument.URI, content)
	postings, ok := fuzzyMatchPayeeTemplate(templates, payee)
	if !ok {
		return emptyInlineCompletionList(), nil
	}

	// Compute alignment columns from the current document so ghost text
	// targets the same columns that Format Document would produce. Parsing
	// here is independent of the payee-template path; for inline completion latency,
	// this is the same Parse cost as the cache-miss path of getPayeeTemplates.
	journal, _ := s.cachedJournal(params.TextDocument.URI, content)
	// Use the document's include tree for commodity formats, so ghost text aligns
	// like Format Document does when the `commodity` directives live elsewhere.
	commodityFormats := formatter.ExtractCommodityFormats(journal.Directives)
	if workspaceFormats := s.commodityFormatsForDocument(params.TextDocument.URI); workspaceFormats != nil {
		commodityFormats = workspaceFormats
	}
	alignment := formatter.ComputeAlignment(journal, content, commodityFormats, formatterOptionsFrom(settings.Formatting))

	insertText := buildInlinePostingsText(postings, settings.Formatting, alignment)

	insertRange := protocol.Range{
		Start: protocol.Position{Line: params.Position.Line, Character: 0},
		End:   protocol.Position{Line: params.Position.Line, Character: params.Position.Character},
	}
	if !s.insertionReadsAlike(params.TextDocument.URI, content, lineNum, protocol.TextEdit{Range: insertRange, NewText: insertText}) {
		return emptyInlineCompletionList(), nil
	}

	item := protocol.InlineCompletionItem{
		InsertText: protocol.String(insertText),
		Range:      &insertRange,
	}

	return &protocol.InlineCompletionList{Items: []protocol.InlineCompletionItem{item}}, nil
}

func emptyInlineCompletionList() *protocol.InlineCompletionList {
	return &protocol.InlineCompletionList{Items: []protocol.InlineCompletionItem{}}
}

func (s *Server) getPayeeTemplates(uri uri.URI, content string) map[string][]analyzer.PostingTemplate {
	if cached, ok := s.payeeTemplatesCache.Load(uri); ok {
		if cachedTemplates, ok := cached.(*cachedPayeeTemplates); ok && cachedTemplates.content == content {
			return cachedTemplates.templates
		}
	}

	var templates map[string][]analyzer.PostingTemplate
	if s.workspace != nil {
		resolved := s.workspace.GetResolvedForFile(uriToPath(uri))
		if resolved != nil {
			templates = analyzer.CollectPayeeTemplatesFromResolved(resolved)
		}
	}
	if templates == nil {
		path := uriToPath(uri)
		journal, _ := s.cachedJournal(uri, content)
		if path != "" && journal != nil && len(journal.Includes) > 0 {
			resolved, _ := s.loader.LoadFromContent(path, content)
			if resolved != nil {
				templates = analyzer.CollectPayeeTemplatesFromResolved(resolved)
			}
		}
		if templates == nil && journal != nil {
			templates = analyzer.CollectPayeeTemplates(journal)
		}
	}

	s.payeeTemplatesCache.Store(uri, &cachedPayeeTemplates{
		content:   content,
		templates: templates,
	})
	return templates
}

func fuzzyMatchPayeeTemplate(templates map[string][]analyzer.PostingTemplate, payee string) ([]analyzer.PostingTemplate, bool) {
	if postings, ok := templates[payee]; ok && len(postings) > 0 {
		return postings, true
	}

	// Iterate in a stable order: two templates can score identically (for
	// example "Amazon" and "Amazon Prime"), and a map iteration would then pick a
	// different suggestion for the same keystroke. Ties are broken by the
	// shortest key and then lexicographically, so the suggestion is reproducible.
	keys := make([]string, 0, len(templates))
	for key := range templates {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	bestScore := 0
	var bestKey string
	for _, key := range keys {
		score := fuzzyMatchScore(key, payee)
		switch {
		case score > bestScore:
			bestScore, bestKey = score, key
		case score == bestScore && score > 0 && bestKey != "" && preferTemplateKey(key, bestKey):
			bestKey = key
		}
	}

	minScore := fuzzyScoreBaseMatch * max(3, utf8.RuneCountInString(payee)/2)
	if bestScore < minScore || bestKey == "" {
		return nil, false
	}

	postings := templates[bestKey]
	if len(postings) == 0 {
		return nil, false
	}
	return postings, true
}

func isTransactionHeaderLine(line string) bool {
	if len(line) == 0 {
		return false
	}

	if !dateRegex.MatchString(line) {
		return false
	}

	spaceIdx := strings.Index(line, " ")
	if spaceIdx == -1 {
		return false
	}

	afterDate := strings.TrimSpace(line[spaceIdx:])
	return afterDate != ""
}

func extractPayeeFromHeader(line string) string {
	if len(line) == 0 {
		return ""
	}

	spaceIdx := strings.Index(line, " ")
	if spaceIdx == -1 {
		return ""
	}

	afterDate := strings.TrimSpace(line[spaceIdx:])
	if afterDate == "" {
		return ""
	}

	for len(afterDate) > 0 && (afterDate[0] == '*' || afterDate[0] == '!') {
		afterDate = strings.TrimSpace(afterDate[1:])
	}

	if len(afterDate) > 0 && afterDate[0] == '(' {
		closeIdx := strings.Index(afterDate, ")")
		if closeIdx != -1 {
			afterDate = strings.TrimSpace(afterDate[closeIdx+1:])
		}
	}

	if commentIdx := strings.Index(afterDate, ";"); commentIdx != -1 {
		afterDate = strings.TrimSpace(afterDate[:commentIdx])
	}

	if pipeIdx := strings.Index(afterDate, "|"); pipeIdx != -1 {
		afterDate = strings.TrimSpace(afterDate[:pipeIdx])
	}

	return afterDate
}

func buildInlinePostingsText(postings []analyzer.PostingTemplate, formatting formattingSettings, alignment formatter.AlignmentInfo) string {
	var sb strings.Builder
	indent := strings.Repeat(" ", formatting.IndentSize)

	for i := range postings {
		p := &postings[i]
		if i > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(indent)
		switch p.Status {
		case ast.StatusCleared:
			sb.WriteString("* ")
		case ast.StatusPending:
			sb.WriteString("! ")
		}
		sb.WriteString(p.Account)

		amountText := renderInlineAmount(*p)
		if amountText != "" {
			// Alignment columns are display cells, so the account prefix must be
			// measured the same way or CJK/emoji accounts shift ghost text.
			accountEnd := formatter.DisplayWidth(indent) + formatter.DisplayWidth(p.Account)
			if p.Status != ast.StatusNone {
				accountEnd += 2
			}
			spaces := amountSpacesFromAlignment(accountEnd, amountText, alignment, formatting)
			sb.WriteString(strings.Repeat(" ", spaces))
			sb.WriteString(amountText)
		}
		if p.Cost != "" {
			sb.WriteString(" ")
			sb.WriteString(p.Cost)
		}
		if p.Assertion != "" {
			sb.WriteString(" ")
			sb.WriteString(p.Assertion)
		}
		if p.Comment != "" {
			sb.WriteString("  ; ")
			sb.WriteString(p.Comment)
		}
	}

	return sb.String()
}

func renderInlineAmount(p analyzer.PostingTemplate) string {
	if p.Amount == "" && p.Commodity == "" {
		return ""
	}

	// A commodity with spaces or punctuation must stay quoted, or the inserted
	// posting is not valid hledger.
	symbol := commodityDisplaySymbol(p.Commodity)

	var sb strings.Builder
	if p.CommodityLeft && symbol != "" {
		sb.WriteString(symbol)
	}
	sb.WriteString(p.Amount)
	if !p.CommodityLeft && symbol != "" {
		sb.WriteString(" ")
		sb.WriteString(symbol)
	}
	return sb.String()
}

// amountSpacesFromAlignment returns the gap between an account ending at
// accountEnd (a display column) and the rendered amount such that the amount lands
// on the same column the formatter would produce for this document. Falls back
// to 2 spaces when alignment is disabled or no usable column was computed.
func amountSpacesFromAlignment(accountEnd int, amountText string, alignment formatter.AlignmentInfo, formatting formattingSettings) int {
	return amountSpacesWithDecimalPrefix(accountEnd, amountText, inlineDecimalPrefix(amountText), alignment, formatting)
}

// amountSpacesWithDecimalPrefix is amountSpacesFromAlignment for an amount whose
// width before its decimal mark, decimalPrefix, is already known.
func amountSpacesWithDecimalPrefix(accountEnd int, amountText string, decimalPrefix int, alignment formatter.AlignmentInfo, formatting formattingSettings) int {
	const minSpaces = 2
	if !formatting.AlignAmounts {
		return minSpaces
	}

	switch formatting.AmountAlignmentMode {
	case "decimal":
		if alignment.DecimalCol > 0 {
			return max(alignment.DecimalCol-accountEnd-decimalPrefix, minSpaces)
		}
	case "left":
		// fall through to AccountCol below
	default:
		// "right" (default): prefer end-column anchoring when available.
		if alignment.AmountEndCol > 0 {
			amountLen := formatter.DisplayWidth(amountText)
			return max(alignment.AmountEndCol-accountEnd-amountLen, minSpaces)
		}
	}

	if alignment.AccountCol > 0 {
		return max(alignment.AccountCol-accountEnd, minSpaces)
	}
	return minSpaces
}

func inlineDecimalPrefix(amountText string) int {
	if idx := strings.Index(amountText, "."); idx >= 0 {
		return formatter.DisplayWidth(amountText[:idx])
	}
	fields := strings.Fields(amountText)
	if len(fields) == 0 {
		return formatter.DisplayWidth(amountText)
	}
	return utf8.RuneCountInString(fields[0])
}

// preferTemplateKey reports whether candidate is a better tie-break than current:
// the shorter key wins, then the lexicographically smaller one.
func preferTemplateKey(candidate, current string) bool {
	if len(candidate) != len(current) {
		return len(candidate) < len(current)
	}
	return candidate < current
}

// insertionReadsAlike reports whether the postings the edit writes on the
// zero-based line, directly under a transaction header, read as the same amounts at every occurrence
// of the document. The text is copied from another transaction, and a number
// like `1,500` is a different value under a different decimal mark; the edit is
// refused rather than writing an amount the occurrences disagree about. A
// document read one way has nothing to disagree about.
func (s *Server) insertionReadsAlike(docURI uri.URI, content string, line int, edit protocol.TextEdit) bool {
	readings := s.occurrenceReadings(docURI, content)
	if len(readings) < 2 {
		return true
	}

	var want string
	for index := range readings {
		journal, ok := readings[index].parseEdited(content, []protocol.TextEdit{edit})
		if !ok {
			return false
		}
		got, ok := amountSignatureAfterHeader(journal, line)
		if !ok {
			return false
		}
		if index == 0 {
			want = got
		} else if got != want {
			return false
		}
	}
	return true
}

// amountSignatureAfterHeader lists the quantity and commodity of every amount of
// the transaction whose header sits directly above the zero-based line.
func amountSignatureAfterHeader(journal *ast.Journal, line int) (string, bool) {
	for i := range journal.Transactions {
		// Transaction ranges are one-based, so the header's number is line.
		if journal.Transactions[i].Range.Start.Line != line {
			continue
		}
		var sb strings.Builder
		for j := range journal.Transactions[i].Postings {
			for _, amount := range postingAmounts(&journal.Transactions[i].Postings[j]) {
				if amount == nil {
					sb.WriteString("-;")
					continue
				}
				sb.WriteString(amount.Quantity.String() + "|" + amount.Commodity.Symbol + ";")
			}
			sb.WriteString("/")
		}
		return sb.String(), true
	}
	return "", false
}
