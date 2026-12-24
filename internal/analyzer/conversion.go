package analyzer

import (
	"fmt"
	"strings"

	"github.com/shopspring/decimal"

	"github.com/juev/hledger-lsp/internal/ast"
	"github.com/juev/hledger-lsp/internal/include"
	"github.com/juev/hledger-lsp/internal/target"
)

// conversionMatch records a costful posting and the two explicit conversion
// legs already accounting for its cost. Positions always refer to the input.
type conversionMatch struct {
	posting, units, cost int
}

// MayInferConversionGain distinguishes parsing-equivalent occurrences whose
// elided amounts can still differ because they consume different lots.
func MayInferConversionGain(journal *ast.Journal, resolved *include.ResolvedJournal) bool {
	var types *AccountTypes
	for _, tx := range journal.Transactions {
		if count, _ := countInferredPostings(tx.Postings); count == 0 {
			continue
		}
		if types == nil {
			types = NewAccountTypes(resolved)
		}
		for _, p := range tx.Postings {
			if p.Virtual == ast.VirtualNone && isConversionAccount(types, p.Account.GetResolvedName()) {
				return true
			}
		}
	}
	return false
}

// finalizedProjection pairs finalized transactions with a mapping from each
// finalized posting to the base posting it belongs to. Synthetic at-cost split
// fragments map to their original posting, so replay and assertions keep
// source indices and aggregate the fragments once.
type finalizedProjection struct {
	transactions  []include.SourcedTransaction
	postingGroups [][]int
	invalidLots   []bool
}

// conversionPreview resolves history-dependent lot postings without replacing
// source postings that finalization removed. Original postings keep their
// source indices; synthetic split fragments are appended and mapped to their
// base posting.
func conversionPreview(version target.Target, resolved *include.ResolvedJournal, sourced []include.SourcedTransaction) finalizedProjection {
	result := append([]include.SourcedTransaction(nil), sourced...)
	groups := make([][]int, len(sourced))
	if !version.IsV2() {
		return finalizedProjection{transactions: result, postingGroups: groups}
	}
	state := newLotState(resolved, version)
	finalized := state.finalizeWithSources(sourced)
	for i := range sourced {
		if !preservesSourcePostings(finalized.postingGroups[i], len(sourced[i].Transaction.Postings)) {
			continue
		}
		result[i] = finalized.transactions[i]
		groups[i] = finalized.postingGroups[i]
	}
	return finalizedProjection{transactions: result, postingGroups: groups, invalidLots: finalized.invalidLots}
}

// preservesSourcePostings reports whether every original posting still sits at
// its source index. A transaction whose written gain was removed does not, and
// keeps its original view instead of shifting later posting refs.
func preservesSourcePostings(groups []int, count int) bool {
	if len(groups) < count {
		return false
	}
	for i := 0; i < count; i++ {
		if groups[i] != i {
			return false
		}
	}
	return true
}

func conversionMatches(version target.Target, postings []ast.Posting, types *AccountTypes, tracksLots func(*ast.Posting) bool) []conversionMatch {
	if version == target.V1 || len(postings) < 3 {
		return nil
	}
	isConversion := func(p ast.Posting) bool {
		return p.Virtual == ast.VirtualNone && isConversionAccount(types, p.Account.GetResolvedName())
	}
	var matches []conversionMatch
	var used map[int]bool
	for i := 0; i+1 < len(postings); i++ {
		if !isConversion(postings[i]) || !isConversion(postings[i+1]) {
			continue
		}
		a, b := &postings[i], &postings[i+1]
		if a.Amount == nil || b.Amount == nil || a.Cost != nil || b.Cost != nil {
			i++
			continue
		}
		match, count := conversionMatch{}, 0
		unpriced, unpricedCount := conversionMatch{}, 0
		for j := range postings {
			p := &postings[j]
			if p.Amount == nil || p.Virtual != ast.VirtualNone || isConversion(*p) || used[j] {
				continue
			}
			units, value := i, i+1
			if p.Cost == nil && (p.LotPrice == nil || p.LotPrice.Cost == nil) {
				if version != target.V201 || tracksLots == nil || !p.Amount.Quantity.IsNegative() || !tracksLots(p) {
					continue
				}
				if !conversionAmountMatches(*a.Amount, p.Amount.Commodity.Symbol, p.Amount.Quantity.Neg(), version) {
					if !conversionAmountMatches(*b.Amount, p.Amount.Commodity.Symbol, p.Amount.Quantity.Neg(), version) {
						continue
					}
					units, value = i+1, i
				}
				unpriced, unpricedCount = conversionMatch{j, units, value}, unpricedCount+1
				continue
			}
			if !matchesConversion(p, a.Amount, b.Amount, version, tracksLots) {
				if !matchesConversion(p, b.Amount, a.Amount, version, tracksLots) {
					continue
				}
				units, value = i+1, i
			}
			match = conversionMatch{j, units, value}
			count++
			if version == target.V201 || count > 1 {
				break
			}
		}
		if count == 0 && unpricedCount == 1 {
			match, count = unpriced, 1
		}
		if count == 1 {
			if used == nil {
				used = make(map[int]bool)
			}
			used[match.posting] = true
			matches = append(matches, match)
		}
		i++
	}
	return matches
}

func matchesConversion(p *ast.Posting, units, value *ast.Amount, version target.Target, tracksLots func(*ast.Posting) bool) bool {
	if !conversionAmountMatches(*units, p.Amount.Commodity.Symbol, p.Amount.Quantity.Neg(), version) {
		return false
	}
	symbol, cost, _ := balanceSumContribution(version, *p)
	if conversionAmountMatches(*value, symbol, cost, version) {
		return true
	}
	if !p.Amount.Quantity.IsNegative() {
		return false
	}
	if p.LotPrice == nil || p.LotPrice.Cost == nil {
		// A collapsed or implicit lot selector is validated against the lots
		// actually consumed, not against the proceeds written as its cost.
		return value.Commodity.Symbol == symbol && (p.LotPrice != nil && p.LotPrice.Braces ||
			version == target.V201 && tracksLots != nil && tracksLots(p))
	}
	basis := p.LotPrice.Cost.Quantity.Neg()
	if !p.LotPrice.IsTotal {
		basis = basis.Mul(p.Amount.Quantity.Abs())
	}
	return conversionAmountMatches(*value, p.LotPrice.Cost.Commodity.Symbol, basis, version)
}

func conversionAmountMatches(leg ast.Amount, symbol string, want decimal.Decimal, version target.Target) bool {
	return (version != target.V201 || leg.Commodity.Symbol == symbol) &&
		leg.Quantity.Sub(want).Abs().LessThanOrEqual(toleranceForPrecision(decimalPrecision(leg.Quantity)))
}

func (s *lotState) checkConversionLotBasis(tx *ast.Transaction, p *ast.Posting, leg *ast.Amount, fragments []heldLot) bool {
	basis := decimal.Zero
	for _, lot := range fragments {
		if lot.costCommodity != leg.Commodity.Symbol {
			s.addDiagnostic("", postingRange(p), CodeLotBasisMismatch, "conversion postings must record the disposed lots in their cost basis commodity", nil)
			return false
		}
		basis = basis.Add(lot.totalBasis())
	}
	if p.Amount.Quantity.IsNegative() {
		basis = basis.Neg()
	}
	difference := leg.Quantity.Sub(basis)
	if difference.Abs().GreaterThan(transactionLocalTolerance(tx, leg.Commodity.Symbol, difference)) {
		s.addDiagnostic("", postingRange(p), CodeLotBasisMismatch,
			fmt.Sprintf("conversion postings must record the disposed units at their cost basis, %s %s", basis, leg.Commodity.Symbol), nil)
		return false
	}
	if p.LotPrice == nil {
		p.LotPrice = &ast.LotPrice{}
	}
	if p.LotPrice.Cost == nil {
		// Make the resolved basis available to the ordinary balancer on this
		// analyzer-owned copy. The parsed selector and source remain untouched.
		p.LotPrice.Cost = &ast.Amount{Quantity: basis.Abs(), Commodity: leg.Commodity}
		p.LotPrice.IsTotal = true
	}
	return true
}

// transactionLocalTolerance mirrors hledger's setLocalGainPrecision: the
// transaction's widest written precision for the commodity, or 0/2 decimals
// when no written style carries a fractional precision.
func transactionLocalTolerance(tx *ast.Transaction, commodity string, difference decimal.Decimal) decimal.Decimal {
	var precision int32
	for i := range tx.Postings {
		p := &tx.Postings[i]
		if p.Virtual != ast.VirtualNone || p.Amount == nil || p.Amount.Commodity.Symbol != commodity {
			continue
		}
		if places := decimalPrecision(p.Amount.Quantity); places > precision {
			precision = places
		}
	}
	if precision >= 1 {
		return toleranceForPrecision(precision)
	}
	rounded := difference.Round(2)
	if rounded.Equal(rounded.Round(0)) {
		return toleranceForPrecision(0)
	}
	return toleranceForPrecision(2)
}

func (s *lotState) finishConversionGain(tx *ast.Transaction, expected map[string]decimal.Decimal) {
	written := make(map[string]decimal.Decimal)
	var missing []int
	for i := range tx.Postings {
		p := &tx.Postings[i]
		if p.Virtual != ast.VirtualNone || s.accountTypes.Type(p.Account.GetResolvedName()) != AccountTypeGain {
			continue
		}
		if p.Amount == nil && p.BalanceAssertion == nil {
			missing = append(missing, i)
		} else if p.Amount != nil {
			commodity := p.Amount.Commodity.Symbol
			written[commodity] = written[commodity].Add(p.Amount.Quantity)
		}
	}
	switch len(missing) {
	case 0:
		s.checkConversionGainWritten(tx, expected, written)
		return
	case 1:
		missingIndex := missing[0]
		// When another real posting is also elided, ordinary balancing must
		// report multiple inferred amounts rather than prefill this one.
		for i := range tx.Postings {
			if i == missingIndex {
				continue
			}
			p := &tx.Postings[i]
			if p.Virtual == ast.VirtualNone && p.Amount == nil && p.BalanceAssertion == nil {
				return
			}
		}
		remaining := make(map[string]decimal.Decimal)
		for _, commodity := range gainCommodities(expected, written) {
			quantity := expected[commodity].Sub(written[commodity])
			if !quantity.IsZero() {
				remaining[commodity] = quantity
			}
		}
		if len(remaining) == 0 {
			if len(expected) == 0 {
				s.checkConversionGainInferred(tx, missingIndex, expected, written)
			}
			return
		}
		base := tx.Postings[missingIndex]
		var replacements []ast.Posting
		for _, commodity := range gainCommodities(remaining) {
			posting := base
			posting.Amount = &ast.Amount{
				Quantity:  decimal.RequireFromString(remaining[commodity].String()),
				Commodity: ast.Commodity{Symbol: commodity},
			}
			replacements = append(replacements, posting)
		}
		tx.Postings[missingIndex] = replacements[0]
		for _, posting := range replacements[1:] {
			tx.Postings = append(tx.Postings, posting)
			s.currentGroups = append(s.currentGroups, s.currentGroups[missingIndex])
		}
	default:
		// Ordinary balancing reports the multiple amountless postings.
	}
}

// checkConversionGainInferred validates an elided gain against the amount
// balancing would infer when the lots realise no expected gain. The inferred
// amount depends on the running balance when a posting assigns a balance, so
// such a transaction waits for the chronological replay pass, which supplies the
// real assigned delta instead of the asserted literal.
func (s *lotState) checkConversionGainInferred(tx *ast.Transaction, gainIndex int, expected, written map[string]decimal.Decimal) {
	if deferredConversionInference(tx) {
		s.conversionInferred = append(s.conversionInferred, conversionInferredCheck{
			tx:           tx,
			sourceOrder:  s.currentIndex,
			gainIndex:    gainIndex,
			path:         s.currentPath,
			expected:     copyGainQuantities(expected),
			written:      copyGainQuantities(written),
			diagnosticAt: len(s.diagnostics),
		})
		return
	}
	real := make([]ast.Posting, 0, len(tx.Postings))
	for i := range tx.Postings {
		if tx.Postings[i].Virtual == ast.VirtualNone {
			real = append(real, tx.Postings[i])
		}
	}
	combined := copyGainQuantities(written)
	for commodity, sum := range sumByCommodityFor(s.version, real, s.accountTypes) {
		addGainQuantity(combined, commodity, sum.Neg())
	}
	s.checkConversionGainWritten(tx, expected, combined)
}

func deferredConversionInference(tx *ast.Transaction) bool {
	for i := range tx.Postings {
		p := &tx.Postings[i]
		if p.Virtual == ast.VirtualNone && p.Amount == nil && p.BalanceAssertion != nil {
			return true
		}
	}
	return false
}

type conversionInferredCheck struct {
	tx           *ast.Transaction
	sourceOrder  int
	gainIndex    int
	path         string
	expected     map[string]decimal.Decimal
	written      map[string]decimal.Decimal
	diagnosticAt int
}

type conversionInferredDiagnostic struct {
	at          int
	sourceOrder int
	diagnostic  SourcedDiagnostic
}

func copyGainQuantities(gains map[string]decimal.Decimal) map[string]decimal.Decimal {
	copied := make(map[string]decimal.Decimal, len(gains))
	for commodity, quantity := range gains {
		copied[commodity] = quantity
	}
	return copied
}

// resolveDeferredConversionInferred replays the finalized transactions to get
// each posting's effective contribution, then resolves the checks that waited
// for a balance assignment's chronological delta.
func (s *lotState) resolveDeferredConversionInferred(transactions []include.SourcedTransaction, groups [][]int, invalidLots []bool) {
	indices := make(map[int]int, len(s.conversionInferred))
	for _, check := range s.conversionInferred {
		indices[check.sourceOrder] = check.gainIndex
	}
	observed := make(map[int]map[string]decimal.Decimal, len(indices))
	observe := func(sourceOrder, postingIndex int, contribution map[string]decimal.Decimal, _ bool) {
		if gainIndex, ok := indices[sourceOrder]; ok && postingIndex == gainIndex {
			observed[sourceOrder] = copyGainQuantities(contribution)
		}
	}
	checkSourcedBalanceWithObserver(transactions, decimal.Zero, JournalCheckOptions{Target: s.version}, s.accountTypes, groups, observe)
	pending := s.resolveConversionInferredChecks(observed)
	if len(pending) == 0 {
		return
	}
	merged := make([]SourcedDiagnostic, 0, len(s.diagnostics)+len(pending))
	next := 0
	for at := 0; at <= len(s.diagnostics); at++ {
		for next < len(pending) && pending[next].at <= at {
			diagnostic := pending[next]
			merged = append(merged, diagnostic.diagnostic)
			if diagnostic.sourceOrder >= 0 && diagnostic.sourceOrder < len(invalidLots) {
				invalidLots[diagnostic.sourceOrder] = true
			}
			next++
		}
		if at < len(s.diagnostics) {
			merged = append(merged, s.diagnostics[at])
		}
	}
	s.diagnostics = merged
}

// resolveConversionInferredChecks evaluates deferred inferred-gain checks
// with the contributions observed during the chronological replay.
func (s *lotState) resolveConversionInferredChecks(observed map[int]map[string]decimal.Decimal) []conversionInferredDiagnostic {
	var diagnostics []conversionInferredDiagnostic
	for _, check := range s.conversionInferred {
		tx := check.tx
		contribution, ok := observed[check.sourceOrder]
		if !ok {
			continue // Replay could not infer an amount; its own diagnostics apply.
		}
		combined := copyGainQuantities(check.written)
		for commodity, quantity := range contribution {
			combined[commodity] = combined[commodity].Add(quantity)
		}
		if message, mismatch := s.conversionGainMismatch(tx, check.expected, combined); mismatch {
			diagnostics = append(diagnostics, conversionInferredDiagnostic{
				at:          check.diagnosticAt,
				sourceOrder: check.sourceOrder,
				diagnostic: SourcedDiagnostic{
					Path:     check.path,
					Range:    tx.Range,
					Severity: SeverityError,
					Code:     CodeLotGainMismatch,
					Message:  message,
					Data:     map[string]any{"kind": "lot"},
				},
			})
		}
	}
	return diagnostics
}

func (s *lotState) checkConversionGainWritten(tx *ast.Transaction, expected, written map[string]decimal.Decimal) {
	if message, mismatch := s.conversionGainMismatch(tx, expected, written); mismatch {
		s.addDiagnostic("", tx.Range, CodeLotGainMismatch, message, nil)
	}
}

func (s *lotState) conversionGainMismatch(tx *ast.Transaction, expected, written map[string]decimal.Decimal) (string, bool) {
	for _, commodity := range gainCommodities(expected, written) {
		want, got := expected[commodity], written[commodity]
		difference := got.Sub(want)
		if difference.Abs().GreaterThan(transactionLocalTolerance(tx, commodity, difference)) || got.IsZero() && !want.IsZero() {
			return fmt.Sprintf("realised gain %s %s must be posted to a Gain account (type: G)", want, commodity), true
		}
	}
	return "", false
}

func isConversionAccount(types *AccountTypes, name string) bool {
	if types != nil {
		for account := name; account != ""; account = parentAccount(account) {
			if kind, ok := types.declared[account]; ok {
				return kind == AccountTypeConversion
			}
		}
	}
	root, rest, split := strings.Cut(strings.ToLower(name), ":")
	if !split || root != "equity" {
		return false
	}
	component, _, _ := strings.Cut(rest, ":")
	switch component {
	case "trade", "trades", "trading", "conversion":
		if types != nil {
			for _, kind := range types.declared {
				if kind == AccountTypeConversion {
					return false
				}
			}
		}
		return true
	}
	return false
}
