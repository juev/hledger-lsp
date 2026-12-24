package analyzer

import (
	"fmt"
	"sort"
	"strings"

	"github.com/shopspring/decimal"

	"github.com/juev/hledger-lsp/internal/ast"
	"github.com/juev/hledger-lsp/internal/include"
	"github.com/juev/hledger-lsp/internal/parser"
	"github.com/juev/hledger-lsp/internal/target"
)

// Lot diagnostic codes.
const (
	CodeLotError            = "LOT_ERROR"
	CodeLotGainMismatch     = "LOT_GAIN_MISMATCH"
	CodeLotInsufficient     = "LOT_INSUFFICIENT"
	CodeLotMissingCost      = "LOT_MISSING_COST"
	CodeLotBasisMismatch    = "LOT_BASIS_MISMATCH"
	CodeLotAmbiguous        = "LOT_AMBIGUOUS"
	CodeLotAliasConflict    = "LOT_ALIAS_CONFLICT"
	CodeLotDuplicateID      = "LOT_DUPLICATE_ID"
	CodeLotMethodConflict   = "LOT_METHOD_CONFLICT"
	CodeLotUnclassified     = "LOT_UNCLASSIFIED"
	CodeLotTransferMismatch = "LOT_TRANSFER_MISMATCH"
)

type lotMethod uint8

const (
	lotFIFO lotMethod = iota
	lotLIFO
	lotHIFO
	lotSPECID
	lotAVERAGE
)

type lotDirection int8

const (
	lotLong lotDirection = iota
	lotShort
)

type heldLot struct {
	account       string
	commodity     string
	date          string
	label         string
	quantity      decimal.Decimal
	cost          decimal.Decimal
	costCommodity string
	totalCost     decimal.Decimal
	acquired      int
}

// totalBasis returns the exact cost basis of the lot's remaining quantity.
// Total-cost acquisitions keep that total instead of rounding it through a unit
// cost and multiplying back.
func (l heldLot) totalBasis() decimal.Decimal {
	if l.totalCost.IsZero() && !l.quantity.IsZero() && !l.cost.IsZero() {
		return l.quantity.Mul(l.cost)
	}
	return l.totalCost
}

type quantityAlias struct {
	canonical string
	factor    decimal.Decimal
}

type lotState struct {
	version             target.Target
	accountTypes        *AccountTypes
	gainAccount         string
	lotful              map[string]lotMethod
	accountLots         map[string]methodOrNone
	aliases             map[string]quantityAlias
	lots                map[string][]*heldLot
	nextOrder           int
	currentPath         string
	currentIndex        int
	currentGroups       []int
	diagnostics         []SourcedDiagnostic
	inferredGains       map[int][]ast.Posting
	writtenGains        map[int][]ast.Posting
	conversionDisposals map[int]bool
	conversionInferred  []conversionInferredCheck
}

type methodOrNone struct {
	method lotMethod
	none   bool
}

func newLotState(resolved *include.ResolvedJournal, version target.Target) *lotState {
	state := &lotState{
		version:             version,
		accountTypes:        NewAccountTypes(resolved),
		lotful:              make(map[string]lotMethod),
		accountLots:         make(map[string]methodOrNone),
		aliases:             make(map[string]quantityAlias),
		lots:                make(map[string][]*heldLot),
		inferredGains:       make(map[int][]ast.Posting),
		writtenGains:        make(map[int][]ast.Posting),
		conversionDisposals: make(map[int]bool),
	}
	if resolved == nil {
		return state
	}
	for _, sourced := range resolved.DirectivesWithSource() {
		switch directive := sourced.Directive.(type) {
		case ast.CommodityDirective:
			state.readCommodityDirective(directive, sourced.Path)
		case ast.AccountDirective:
			state.readAccountDirective(directive, sourced.Path)
		}
	}
	return state
}

func (s *lotState) readCommodityDirective(directive ast.CommodityDirective, path string) {
	symbol := directive.Commodity.Symbol
	if symbol == "" {
		return
	}
	for _, tag := range directive.Tags {
		switch tag.Name {
		case "lots":
			if strings.EqualFold(strings.TrimSpace(tag.Value), "NONE") {
				s.addDiagnostic(path, tag.Range, CodeLotError, "a commodity lots: tag cannot be NONE", nil)
				continue
			}
			method, ok := parseLotMethod(tag.Value)
			if !ok && strings.TrimSpace(tag.Value) != "" {
				s.addDiagnostic(path, tag.Range, CodeLotError, fmt.Sprintf("invalid lots method %q", tag.Value), nil)
			}
			s.lotful[symbol] = method
		case "alias":
			amount, err := parser.ParseAmount(tag.Value, parser.AmountValidation{Target: target.V2})
			if err != nil || amount == nil || amount.Commodity.Symbol == "" || amount.Quantity.IsZero() {
				continue
			}
			alias := amount.Commodity.Symbol
			if existing, ok := s.aliases[alias]; ok && (!existing.factor.Equal(amount.Quantity) || existing.canonical != symbol) {
				s.addDiagnostic(path, tag.Range, CodeLotAliasConflict, fmt.Sprintf("conflicting quantity aliases for %s", alias), nil)
				continue
			}
			s.aliases[alias] = quantityAlias{canonical: symbol, factor: amount.Quantity}
		}
	}
	if value, ok := directive.Subdirs["lots"]; ok {
		if method, valid := parseLotMethod(value); valid {
			s.lotful[symbol] = method
		}
	}
}

func (s *lotState) readAccountDirective(directive ast.AccountDirective, path string) {
	name := directive.Account.GetResolvedName()
	for _, tag := range directive.Tags {
		if tag.Name != "lots" {
			continue
		}
		s.readAccountLots(name, tag.Value, path, tag.Range)
	}
	if value, ok := directive.Subdirs["lots"]; ok {
		s.readAccountLots(name, value, path, directive.Range)
	}
}

func (s *lotState) readAccountLots(account, value, path string, rng ast.Range) {
	value = strings.TrimSpace(value)
	if strings.EqualFold(value, "NONE") {
		s.accountLots[account] = methodOrNone{none: true}
		return
	}
	if method, ok := parseLotMethod(value); ok {
		if value == "" {
			s.addDiagnostic(path, rng, CodeLotError, "an account lots: tag needs a method or NONE", nil)
			return
		}
		s.accountLots[account] = methodOrNone{method: method}
		return
	}
	s.addDiagnostic(path, rng, CodeLotError, fmt.Sprintf("invalid lots method %q", value), nil)
}

func parseLotMethod(value string) (lotMethod, bool) {
	value = strings.ToUpper(strings.TrimSpace(value))
	value = strings.TrimSuffix(value, "ALL")
	switch value {
	case "", "FIFO":
		return lotFIFO, true
	case "LIFO":
		return lotLIFO, true
	case "HIFO":
		return lotHIFO, true
	case "SPECID":
		return lotSPECID, true
	case "AVERAGE":
		return lotAVERAGE, true
	}
	return lotFIFO, false
}

func (s *lotState) addDiagnostic(path string, rng ast.Range, code, message string, _ map[string]any) {
	if path == "" {
		path = s.currentPath
	}
	data := map[string]any{"kind": "lot"}
	s.diagnostics = append(s.diagnostics, SourcedDiagnostic{
		Path: path, Range: rng, Severity: SeverityError, Code: code, Message: message, Data: data,
	})
}

func (s *lotState) isLotful(commodity string) bool {
	_, ok := s.lotful[commodity]
	return ok
}

func (s *lotState) optedOut(account string) bool {
	for name := account; name != ""; name = parentAccount(name) {
		if entry, ok := s.accountLots[name]; ok {
			return entry.none
		}
	}
	return false
}

func (s *lotState) methodFor(account, commodity string) lotMethod {
	for name := account; name != ""; name = parentAccount(name) {
		if entry, ok := s.accountLots[name]; ok && !entry.none {
			return entry.method
		}
	}
	if method, ok := s.lotful[commodity]; ok {
		return method
	}
	return lotFIFO
}

func (s *lotState) gain() string {
	if s.gainAccount != "" {
		return s.gainAccount
	}
	var accounts []string
	for _, journalLots := range s.lots {
		for _, lot := range journalLots {
			accounts = append(accounts, lot.account)
		}
	}
	return s.accountTypes.GainAccount(accounts)
}

// CheckJournalBalanceWithLots runs the hledger 2 lot stages and then the
// ordinary balance pass on analyzer-owned transaction copies.
func CheckJournalBalanceWithLots(resolved *include.ResolvedJournal, userTolerance decimal.Decimal, opts JournalCheckOptions) []SourcedDiagnostic {
	if resolved == nil {
		return nil
	}
	sourced := resolved.TransactionsWithSource()
	if !opts.Target.IsV2() {
		return CheckJournalBalance(resolved, userTolerance, opts)
	}
	state := newLotState(resolved, opts.Target)
	projection := state.finalizeWithSources(sourced)
	balanceTx := projection.transactions
	// A standalone include does not know the lots acquired outside it. Its lot
	// stages still make the local transaction balance like hledger, but only the
	// root tree reports state-dependent lot verdicts.
	var diagnostics []SourcedDiagnostic
	if !opts.PartialContext {
		diagnostics = append(diagnostics, state.diagnostics...)
	}
	diagnostics = append(diagnostics, checkSourcedBalance(balanceTx, userTolerance, opts, state.accountTypes, projection.postingGroups)...)
	return diagnostics
}

// FinalizeJournalLots returns analyzer-owned transactions with inferred gain
// postings. It is the lot-stage handoff for consumers that need the finalized
// journal, such as assert evaluation.
func FinalizeJournalLots(resolved *include.ResolvedJournal, opts JournalCheckOptions) []include.SourcedTransaction {
	return finalizeJournalLotsWithSources(resolved, opts).transactions
}

func finalizeJournalLotsWithSources(resolved *include.ResolvedJournal, opts JournalCheckOptions) finalizedProjection {
	if resolved == nil || !opts.Target.IsV2() {
		return finalizedProjection{}
	}
	state := newLotState(resolved, opts.Target)
	projection := state.finalizeWithSources(resolved.TransactionsWithSource())
	for i := range projection.transactions {
		for _, gains := range [][]ast.Posting{state.inferredGains[i], state.writtenGains[i]} {
			for _, gain := range gains {
				postingIndex := len(projection.transactions[i].Transaction.Postings)
				projection.transactions[i].Transaction.Postings = append(projection.transactions[i].Transaction.Postings, gain)
				projection.postingGroups[i] = append(projection.postingGroups[i], postingIndex)
			}
		}
	}
	return projection
}

// finalize copies transactions, adds acquire costs inferred from lot basis,
// removes written gain postings from the balancing view, and replays lots.
func (s *lotState) finalize(sourced []include.SourcedTransaction) []include.SourcedTransaction {
	return s.finalizeWithSources(sourced).transactions
}

func (s *lotState) finalizeWithSources(sourced []include.SourcedTransaction) finalizedProjection {
	ordered := make([]int, len(sourced))
	for i := range ordered {
		ordered[i] = i
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		return compareDates(sourced[ordered[i]].Transaction.Date, sourced[ordered[j]].Transaction.Date) < 0
	})

	result := make([]include.SourcedTransaction, len(sourced))
	groups := make([][]int, len(sourced))
	for i := range sourced {
		result[i] = sourced[i]
		result[i].Transaction = cloneTransaction(sourced[i].Transaction)
		stateConvertAliases(&result[i].Transaction, s.aliases)
		groups[i] = make([]int, len(result[i].Transaction.Postings))
		for posting := range groups[i] {
			groups[i][posting] = posting
		}
	}
	accounts := make([]string, 0)
	for _, source := range result {
		for i := range source.Transaction.Postings {
			accounts = append(accounts, source.Transaction.Postings[i].Account.GetResolvedName())
		}
	}
	s.gainAccount = s.accountTypes.GainAccount(accounts)
	invalidLots := make([]bool, len(sourced))
	for _, index := range ordered {
		s.currentIndex = index
		s.currentGroups = groups[index]
		before := len(s.diagnostics)
		s.processTransaction(&result[index].Transaction, result[index].Path)
		invalidLots[index] = len(s.diagnostics) > before
		groups[index] = s.currentGroups
	}
	if len(s.conversionInferred) > 0 {
		s.resolveDeferredConversionInferred(result, groups, invalidLots)
	}
	return finalizedProjection{transactions: result, postingGroups: groups, invalidLots: invalidLots}
}

func cloneTransaction(tx ast.Transaction) ast.Transaction {
	clone := tx
	clone.Postings = append([]ast.Posting(nil), tx.Postings...)
	for i := range clone.Postings {
		if clone.Postings[i].Amount != nil {
			amount := *clone.Postings[i].Amount
			clone.Postings[i].Amount = &amount
		}
		if clone.Postings[i].Cost != nil {
			cost := *clone.Postings[i].Cost
			clone.Postings[i].Cost = &cost
		}
		if clone.Postings[i].LotSubaccountCost != nil {
			cost := *clone.Postings[i].LotSubaccountCost
			clone.Postings[i].LotSubaccountCost = &cost
		}
		if clone.Postings[i].LotPrice != nil {
			lot := *clone.Postings[i].LotPrice
			if lot.Cost != nil {
				cost := *lot.Cost
				lot.Cost = &cost
			}
			clone.Postings[i].LotPrice = &lot
		}
	}
	return clone
}

func stateConvertAliases(tx *ast.Transaction, aliases map[string]quantityAlias) {
	if len(aliases) == 0 {
		return
	}
	convert := func(amount *ast.Amount) {
		if amount == nil {
			return
		}
		alias, ok := aliases[amount.Commodity.Symbol]
		if !ok || alias.factor.IsZero() {
			return
		}
		amount.Quantity = amount.Quantity.DivRound(alias.factor, 255)
		amount.Commodity.Symbol = alias.canonical
	}
	for i := range tx.Postings {
		posting := &tx.Postings[i]
		convert(posting.Amount)
		if posting.Cost != nil {
			convert(&posting.Cost.Amount)
		}
		if posting.LotPrice != nil {
			convert(posting.LotPrice.Cost)
		}
		convert(posting.LotSubaccountCost)
	}
}

type lotSelector struct {
	date  string
	label string
	cost  *ast.Amount
}

func (s *lotState) processTransaction(tx *ast.Transaction, path string) {
	s.currentPath = path
	matches := conversionMatches(s.version, tx.Postings, s.accountTypes, func(p *ast.Posting) bool {
		name := p.Account.GetResolvedName()
		return s.isLotful(p.Amount.Commodity.Symbol) && !s.optedOut(name) && s.accountTypes.LotDirection(name) != LotDirectionNone
	})
	var conversionLegs map[int]bool
	var conversionBasis map[int]int
	if len(matches) > 0 {
		conversionLegs = make(map[int]bool, 2*len(matches))
		conversionBasis = make(map[int]int, len(matches))
		for _, match := range matches {
			conversionLegs[match.units], conversionLegs[match.cost] = true, true
			conversionBasis[match.posting] = match.cost
		}
	}
	type postingInfo struct {
		index      int
		absQty     decimal.Decimal
		transferTo int
	}

	var infos []postingInfo
	byKey := make(map[string][]int)
	for i := range tx.Postings {
		p := &tx.Postings[i]
		if p.Amount == nil || p.Virtual != ast.VirtualNone || p.Amount.Quantity.IsZero() || conversionLegs[i] || p.UnparsedTail.End.Offset > p.UnparsedTail.Start.Offset {
			continue
		}
		commodity := p.Amount.Commodity.Symbol
		account := p.Account.GetResolvedName()
		conversion := isConversionAccount(s.accountTypes, account)
		if !s.lotPostingRelevant(p) || s.optedOut(account) || conversion && s.version == target.V201 {
			continue
		}
		if !conversion && !s.holdsLots(account) && !hasLotBasis(p) && !s.hasLotSubaccount(p) {
			continue
		}
		info := postingInfo{index: i, absQty: p.Amount.Quantity.Abs(), transferTo: -1}
		infos = append(infos, info)
		byKey[commodity] = append(byKey[commodity], len(infos)-1)
	}

	// Exact one-to-one transfer pairs: opposite signs, equal quantity, different
	// accounts, no transacted cost.
	var transfers map[int]bool
	for _, indexes := range byKey {
		for _, pi := range indexes {
			if infos[pi].transferTo >= 0 {
				continue
			}
			p := &tx.Postings[infos[pi].index]
			if p.Amount.Quantity.IsNegative() || p.Cost != nil {
				continue
			}
			for _, ni := range indexes {
				if ni == pi || infos[ni].transferTo >= 0 {
					continue
				}
				n := &tx.Postings[infos[ni].index]
				if !n.Amount.Quantity.IsNegative() || n.Cost != nil || lotAccount(n.Account.GetResolvedName()) == lotAccount(p.Account.GetResolvedName()) {
					continue
				}
				if infos[ni].absQty.Equal(infos[pi].absQty) {
					infos[pi].transferTo, infos[ni].transferTo = ni, pi
					if transfers == nil {
						transfers = make(map[int]bool)
					}
					transfers[infos[pi].index], transfers[infos[ni].index] = true, true
					break
				}
			}
		}
	}

	atCost := s.inKindOutflowState(tx, transfers)
	transferFragments := make(map[int][]heldLot)
	totalGains := make(map[string]decimal.Decimal)
	gainPostings := make([]int, 0)
	disposed := false
	conversionDisposal := false
	for i := range tx.Postings {
		p := &tx.Postings[i]
		if p.Amount != nil && p.Virtual == ast.VirtualNone && s.accountTypes.Type(p.Account.GetResolvedName()) == AccountTypeGain {
			gainPostings = append(gainPostings, i)
		}
	}

	// Acquisitions, disposals and transfer sources in parse order.
	for pi := range infos {
		index := infos[pi].index
		p := &tx.Postings[index]
		if p.Amount == nil {
			continue
		}
		if s.accountTypes.Type(p.Account.GetResolvedName()) == AccountTypeGain {
			gainPostings = append(gainPostings, index)
			continue
		}
		if atCost != nil {
			if plan, ok := atCost.sources[index]; ok {
				fragments, ok := s.reduceLots(p, p.Amount.Quantity.Abs())
				if !ok {
					plan.failed = true
				} else {
					plan.fragments[index] = make([]atCostFragment, len(fragments))
					for j := range fragments {
						plan.fragments[index][j] = atCostFragment{
							quantity:      fragments[j].quantity,
							unitCost:      fragments[j].cost,
							costCommodity: fragments[j].costCommodity,
						}
					}
				}
				continue
			}
			if atCost.receipts[index] {
				continue
			}
		}
		direction := s.directionFor(p)
		inflow := p.Amount.Quantity.IsPositive()
		if direction == lotShort {
			inflow = p.Amount.Quantity.IsNegative()
		}
		if infos[pi].transferTo >= 0 {
			if inflow {
				// destination is handled after the source
				continue
			}
			fragments, ok := s.reduceLots(p, infos[pi].absQty)
			if !ok {
				continue
			}
			transferFragments[pi] = fragments
			continue
		}
		if inflow {
			s.acquire(tx, p)
			continue
		}
		disposed = true
		fragments, ok := s.reduceLots(p, infos[pi].absQty)
		if !ok {
			continue
		}
		if leg, matched := conversionBasis[index]; matched {
			conversionDisposal = true
			if s.version == target.V201 && !s.checkConversionLotBasis(tx, p, tx.Postings[leg].Amount, fragments) {
				continue
			}
			if s.version == target.V201 && p.Cost == nil {
				continue // An unpriced conversion disposal records no realised gain.
			}
		}
		gain, ok := s.dispose(tx, p, fragments)
		if !ok {
			continue
		}
		mergeGains(totalGains, gain)
	}

	// Apply transfer destinations from their matched sources.
	for pi := range infos {
		if infos[pi].transferTo < 0 {
			continue
		}
		source := infos[pi].transferTo
		if fragments, ok := transferFragments[source]; ok {
			for _, fragment := range fragments {
				fragment.account = lotAccount(tx.Postings[infos[pi].index].Account.GetResolvedName())
				fragment.acquired = s.nextOrder
				s.nextOrder++
				s.lots[fragment.commodity] = append(s.lots[fragment.commodity], &fragment)
			}
		}
	}

	if !disposed {
		gainPostings = nil
	}
	if conversionDisposal {
		// Conversion legs already price the units at basis. A gain posting is
		// needed in the native balancing sum, unlike a sale priced at proceeds.
		s.conversionDisposals[s.currentIndex] = true
		if s.version == target.V201 {
			s.finishConversionGain(tx, negateGains(totalGains))
		}
		s.applyInKindOutflows(tx, atCost, nil)
		return
	}

	// Remove written gain postings from the balance copy: hledger sets them
	// aside and validates their amount after lot matching.
	remove := make(map[int]bool, len(gainPostings))
	writtenGain := make(map[string]decimal.Decimal)
	for _, index := range gainPostings {
		p := &tx.Postings[index]
		s.writtenGains[s.currentIndex] = append(s.writtenGains[s.currentIndex], *p)
		if p.Amount != nil {
			commodity := p.Amount.Commodity.Symbol
			writtenGain[commodity] = writtenGain[commodity].Add(p.Amount.Quantity)
		}
		remove[index] = true
	}
	if disposed && (len(totalGains) > 0 || len(gainPostings) > 0) {
		expected := negateGains(totalGains)
		if len(gainPostings) > 0 {
			if !gainAmountsEqual(writtenGain, expected) {
				s.addDiagnostic("", postingRange(&tx.Postings[gainPostings[0]]), CodeLotGainMismatch,
					fmt.Sprintf("realised gain %s does not match the calculated gain %s", formatGains(writtenGain), formatGains(expected)), nil)
			}
		} else {
			s.inferGainPostings(tx, expected)
		}
	}
	var remap map[int]int
	if len(remove) > 0 {
		postings := make([]ast.Posting, 0, len(tx.Postings)-len(remove))
		if atCost != nil {
			remap = make(map[int]int, len(tx.Postings)-len(remove))
		}
		for index := range tx.Postings {
			if !remove[index] {
				if remap != nil {
					remap[index] = len(postings)
				}
				postings = append(postings, tx.Postings[index])
			}
		}
		tx.Postings = postings
		if len(remove) > 0 {
			s.currentGroups = make([]int, len(postings))
			for posting := range s.currentGroups {
				s.currentGroups[posting] = posting
			}
		}
	}
	s.applyInKindOutflows(tx, atCost, remap)
}

func (s *lotState) directionFor(p *ast.Posting) lotDirection {
	if s.accountTypes.LotDirection(p.Account.GetResolvedName()) == LotDirectionShort {
		return lotShort
	}
	return lotLong
}

func hasLotBasis(p *ast.Posting) bool {
	return p.LotPrice != nil && (p.LotPrice.Cost != nil || p.LotPrice.Date != "" || p.LotPrice.Label != "" || p.LotPrice.Braces)
}

func (s *lotState) hasLotSubaccount(p *ast.Posting) bool {
	_, ok := parser.ParseLotSubaccount(p.Account.GetResolvedName())
	return ok
}

type basisInfo struct {
	date  string
	label string
	cost  *ast.Amount
}

func (s *lotState) postingBasis(p *ast.Posting) (basisInfo, bool) {
	var basis basisInfo
	if p.LotPrice != nil {
		basis.date, basis.label, basis.cost = p.LotPrice.Date, p.LotPrice.Label, p.LotPrice.Cost
	}
	if name, ok := parser.ParseLotSubaccount(p.Account.GetResolvedName()); ok {
		if basis.date != "" && name.Date != "" && basis.date != name.Date || basis.label != "" && name.Label != "" && basis.label != name.Label {
			s.addDiagnostic("", postingRange(p), CodeLotBasisMismatch, "lot subaccount and amount annotation disagree", nil)
			return basis, false
		}
		if basis.date == "" {
			basis.date = name.Date
		}
		if basis.label == "" {
			basis.label = name.Label
		}
		if name.Cost != "" {
			cost := p.LotSubaccountCost
			if s.version == target.V2 {
				// hledger 2.0 interpreted lot names without the file's number style.
				cost, _ = parser.ParseAmount(name.Cost, parser.AmountValidation{Target: target.V2})
			}
			if cost == nil {
				s.addDiagnostic("", postingRange(p), CodeLotBasisMismatch, "invalid lot subaccount cost", nil)
				return basis, false
			}
			if basis.cost == nil {
				basis.cost = cost
			} else if !cost.Quantity.Equal(basis.cost.Quantity) || cost.Commodity.Symbol != basis.cost.Commodity.Symbol {
				s.addDiagnostic("", postingRange(p), CodeLotBasisMismatch, "lot subaccount and amount annotation disagree", nil)
				return basis, false
			}
		}
	}
	return basis, true
}

func transactedUnit(p *ast.Posting) (decimal.Decimal, string, bool) {
	if p.Cost == nil || p.Amount == nil || p.Amount.Quantity.IsZero() {
		return decimal.Zero, "", false
	}
	quantity := p.Amount.Quantity.Abs()
	unit := p.Cost.Amount.Quantity.Abs()
	if p.Cost.IsTotal {
		unit = unit.DivRound(quantity, 255)
	}
	return unit, p.Cost.Amount.Commodity.Symbol, true
}

func unitCost(amount *ast.Amount, quantity decimal.Decimal, total bool) (decimal.Decimal, string) {
	quantity = quantity.Abs()
	unit := amount.Quantity.Abs()
	if total && !quantity.IsZero() {
		unit = unit.DivRound(quantity, 255)
	}
	return unit, amount.Commodity.Symbol
}

func (s *lotState) acquire(tx *ast.Transaction, p *ast.Posting) {
	basis, ok := s.postingBasis(p)
	if !ok {
		return
	}
	date := basis.date
	if date == "" {
		date = lotDateString(tx.Date)
	}
	quantity := p.Amount.Quantity.Abs()
	var cost decimal.Decimal
	var costCommodity string
	transacted, transactedCommodity, hasTransacted := transactedUnit(p)
	if basis.cost != nil {
		cost, costCommodity = unitCost(basis.cost, quantity, p.LotPrice != nil && p.LotPrice.IsTotal)
		if hasTransacted {
			writtenPlaces := int32(0)
			if basis.cost.Quantity.Exponent() < 0 {
				writtenPlaces = -basis.cost.Quantity.Exponent()
			}
			if !cost.Round(writtenPlaces).Equal(transacted.Round(writtenPlaces)) || costCommodity != transactedCommodity {
				s.addDiagnostic("", postingRange(p), CodeLotBasisMismatch, "lot cost basis disagrees with the transacted cost", nil)
				return
			}
			cost, costCommodity = transacted, transactedCommodity
		}
	} else if hasTransacted {
		cost, costCommodity = transacted, transactedCommodity
	} else {
		s.addDiagnostic("", postingRange(p), CodeLotMissingCost, "lot acquisition has no cost basis or transacted cost", nil)
		return
	}
	var totalCost decimal.Decimal
	switch {
	case hasTransacted && p.Cost.IsTotal:
		totalCost = p.Cost.Amount.Quantity.Abs()
	case hasTransacted:
		totalCost = quantity.Mul(transacted)
	case basis.cost != nil && p.LotPrice != nil && p.LotPrice.IsTotal:
		totalCost = basis.cost.Quantity.Abs()
	default:
		totalCost = quantity.Mul(cost)
	}
	account := lotAccount(p.Account.GetResolvedName())
	if s.methodFor(account, p.Amount.Commodity.Symbol) == lotAVERAGE {
		cost, totalCost = s.averageIn(account, p.Amount.Commodity.Symbol, quantity, totalCost)
	}
	s.addLot(heldLot{
		account:       account,
		commodity:     p.Amount.Commodity.Symbol,
		date:          date,
		label:         basis.label,
		quantity:      quantity,
		cost:          cost,
		costCommodity: costCommodity,
		totalCost:     totalCost,
		acquired:      s.nextOrder,
	})
	s.nextOrder++
	// Infer the transacted cost from the basis so an elided cash posting
	// balances at the lot cost.
	if p.Cost == nil && basis.cost != nil {
		p.Cost = &ast.Cost{Amount: ast.Amount{Quantity: cost, Commodity: ast.Commodity{Symbol: costCommodity}}, IsTotal: false}
	}
}

func (s *lotState) addLot(lot heldLot) {
	existing := s.lots[lot.commodity]
	collision := false
	for _, other := range existing {
		if other.date == lot.date && other.label == lot.label {
			collision = true
			break
		}
	}
	if collision {
		if lot.label == "" {
			// Same-date acquisitions need unique labels and stable order.
			count := 0
			for _, same := range existing {
				if same.date != lot.date {
					continue
				}
				count++
				if same.label == "" {
					same.label = fmt.Sprintf("%04d", count)
				}
			}
			lot.label = fmt.Sprintf("%04d", count+1)
		} else {
			s.addDiagnostic("", ast.Range{}, CodeLotDuplicateID, "duplicate lot id "+lot.date+", "+lot.label, nil)
		}
	}
	s.lots[lot.commodity] = append(s.lots[lot.commodity], &lot)
}

// averageIn merges a new acquisition into the account's AVERAGE pool and
// returns the shared unit cost plus the exact total basis allocated to the new
// lot. The pool's total basis is redistributed across lots without rounding
// through the unit cost, so partial and complete disposals conserve it exactly.
func (s *lotState) averageIn(account, commodity string, quantity, acquisitionCost decimal.Decimal) (decimal.Decimal, decimal.Decimal) {
	var pooled []*heldLot
	totalQty := decimal.Zero
	totalCost := acquisitionCost
	for _, lot := range s.lots[commodity] {
		if lot.account == account && lot.quantity.IsPositive() {
			pooled = append(pooled, lot)
			totalQty = totalQty.Add(lot.quantity)
			totalCost = totalCost.Add(lot.totalBasis())
		}
	}
	poolQty := totalQty.Add(quantity)
	if poolQty.IsZero() {
		return acquisitionCost, acquisitionCost
	}
	average := totalCost.DivRound(poolQty, 255)
	allocated := decimal.Zero
	for _, lot := range pooled {
		lot.cost = average
		lot.totalCost = totalCost.Mul(lot.quantity).DivRound(poolQty, 255)
		allocated = allocated.Add(lot.totalCost)
	}
	return average, totalCost.Sub(allocated)
}

func (s *lotState) reduceLots(p *ast.Posting, quantity decimal.Decimal) ([]heldLot, bool) {
	basis, ok := s.postingBasis(p)
	if !ok {
		return nil, false
	}
	selector := lotSelector(basis)
	account := lotAccount(p.Account.GetResolvedName())
	selected, err := s.selectLots(account, p.Amount.Commodity.Symbol, quantity, selector, s.methodFor(account, p.Amount.Commodity.Symbol))
	if err != nil {
		s.addDiagnostic("", postingRange(p), CodeLotInsufficient, err.Error(), nil)
		return nil, false
	}
	var fragments []heldLot
	for _, lot := range selected {
		fragments = append(fragments, *lot)
	}
	return fragments, true
}

func (s *lotState) dispose(tx *ast.Transaction, p *ast.Posting, fragments []heldLot) (map[string]decimal.Decimal, bool) {
	if p.Cost != nil && p.Amount != nil && !p.Amount.Quantity.IsZero() {
		if p.Cost.IsTotal {
			// Use the written total directly; dividing it into a unit cost and
			// multiplying back loses precision for non-terminating fractions.
			return disposalGainsFromTotal(fragments, p.Cost.Amount.Quantity.Abs(), p.Cost.Amount.Commodity.Symbol, s.directionFor(p)), true
		}
		if unit, costCommodity, ok := transactedUnit(p); ok {
			return disposalGainsFromUnit(fragments, unit, costCommodity, s.directionFor(p)), true
		}
	}
	total, costCommodity, ok := s.inferDisposalProceeds(tx, p)
	if !ok {
		s.addDiagnostic("", postingRange(p), CodeLotMissingCost, "lot disposal has no transacted cost", nil)
		return nil, false
	}
	return disposalGainsFromTotal(fragments, total, costCommodity, s.directionFor(p)), true
}

func disposalGainsFromUnit(fragments []heldLot, unit decimal.Decimal, costCommodity string, direction lotDirection) map[string]decimal.Decimal {
	gains := make(map[string]decimal.Decimal)
	sign := decimal.NewFromInt(-1)
	if direction == lotShort {
		sign = decimal.NewFromInt(1)
	}
	for _, lot := range fragments {
		basisCommodity := lot.costCommodity
		if basisCommodity == "" {
			basisCommodity = costCommodity
		}
		addGainQuantity(gains, basisCommodity, lot.totalBasis().Mul(sign))
		addGainQuantity(gains, costCommodity, lot.quantity.Mul(unit).Mul(sign).Neg())
	}
	return gains
}

func disposalGainsFromTotal(fragments []heldLot, total decimal.Decimal, costCommodity string, direction lotDirection) map[string]decimal.Decimal {
	gains := make(map[string]decimal.Decimal)
	sign := decimal.NewFromInt(-1)
	if direction == lotShort {
		sign = decimal.NewFromInt(1)
	}
	for _, lot := range fragments {
		basisCommodity := lot.costCommodity
		if basisCommodity == "" {
			basisCommodity = costCommodity
		}
		addGainQuantity(gains, basisCommodity, lot.totalBasis().Mul(sign))
	}
	addGainQuantity(gains, costCommodity, total.Mul(sign).Neg())
	return gains
}

func (s *lotState) inferDisposalProceeds(tx *ast.Transaction, disposal *ast.Posting) (decimal.Decimal, string, bool) {
	commodity := disposal.Amount.Commodity.Symbol
	proceeds := make(map[string]decimal.Decimal)
	for i := range tx.Postings {
		p := &tx.Postings[i]
		if p.Amount == nil || p.Virtual != ast.VirtualNone || p.Amount.Commodity.Symbol == commodity || hasLotBasis(p) ||
			s.accountTypes.Type(p.Account.GetResolvedName()) == AccountTypeGain {
			continue
		}
		proceeds[p.Amount.Commodity.Symbol] = proceeds[p.Amount.Commodity.Symbol].Add(p.Amount.Quantity)
	}
	if disposal.Amount.Quantity.IsZero() {
		return decimal.Zero, "", false
	}
	symbols := make([]string, 0, len(proceeds))
	for symbol := range proceeds {
		symbols = append(symbols, symbol)
	}
	sort.Strings(symbols)
	for _, symbol := range symbols {
		total := proceeds[symbol]
		if total.IsZero() {
			continue
		}
		return total.Abs(), symbol, true
	}
	return decimal.Zero, "", false
}

func addGainQuantity(gains map[string]decimal.Decimal, commodity string, quantity decimal.Decimal) {
	if commodity == "" || quantity.IsZero() {
		return
	}
	sum := gains[commodity].Add(quantity)
	if sum.IsZero() {
		delete(gains, commodity)
		return
	}
	gains[commodity] = sum
}

func mergeGains(dst, src map[string]decimal.Decimal) {
	for commodity, quantity := range src {
		addGainQuantity(dst, commodity, quantity)
	}
}

func negateGains(gains map[string]decimal.Decimal) map[string]decimal.Decimal {
	expected := make(map[string]decimal.Decimal, len(gains))
	for commodity, quantity := range gains {
		if !quantity.IsZero() {
			expected[commodity] = quantity.Neg()
		}
	}
	return expected
}

func gainCommodities(maps ...map[string]decimal.Decimal) []string {
	seen := make(map[string]bool)
	for _, gains := range maps {
		for commodity := range gains {
			seen[commodity] = true
		}
	}
	commodities := make([]string, 0, len(seen))
	for commodity := range seen {
		commodities = append(commodities, commodity)
	}
	sort.Strings(commodities)
	return commodities
}

func gainAmountsEqual(written, expected map[string]decimal.Decimal) bool {
	for _, commodity := range gainCommodities(written, expected) {
		if !written[commodity].Equal(expected[commodity]) {
			return false
		}
	}
	return true
}

func formatGains(gains map[string]decimal.Decimal) string {
	commodities := gainCommodities(gains)
	if len(commodities) == 0 {
		return "0"
	}
	parts := make([]string, 0, len(commodities))
	for _, commodity := range commodities {
		parts = append(parts, fmt.Sprintf("%s %s", gains[commodity].String(), commodity))
	}
	return strings.Join(parts, ", ")
}

func (s *lotState) inferGainPostings(tx *ast.Transaction, expected map[string]decimal.Decimal) {
	for _, commodity := range gainCommodities(expected) {
		quantity := expected[commodity]
		if quantity.IsZero() {
			continue
		}
		s.inferredGains[s.currentIndex] = append(s.inferredGains[s.currentIndex], ast.Posting{
			Account: ast.Account{Name: s.gain(), ResolvedName: s.gain()},
			Amount:  &ast.Amount{Quantity: quantity, Commodity: ast.Commodity{Symbol: commodity}},
			Range:   tx.Range,
		})
	}
}

func (s *lotState) selectLots(account, commodity string, quantity decimal.Decimal, selector lotSelector, method lotMethod) ([]*heldLot, error) {
	candidates := make([]*heldLot, 0)
	for _, lot := range s.lots[commodity] {
		if lot.account != account || !lot.quantity.IsPositive() {
			continue
		}
		if selector.date != "" && lot.date != selector.date {
			continue
		}
		if selector.label != "" && lot.label != selector.label {
			continue
		}
		if selector.cost != nil {
			unit := selector.cost.Quantity.Abs()
			writtenPlaces := int32(0)
			if exponent := selector.cost.Quantity.Exponent(); exponent < 0 {
				writtenPlaces = -exponent
			}
			matches := lot.cost.Equal(unit) ||
				lot.cost.Round(8).Equal(unit.Round(8)) ||
				lot.cost.Round(writtenPlaces).Equal(unit)
			if selector.cost.Commodity.Symbol != lot.costCommodity || !matches {
				continue
			}
		}
		candidates = append(candidates, lot)
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("no lots available in %s for %s", account, commodity)
	}
	if method == lotSPECID && selector.date == "" && selector.label == "" && selector.cost == nil {
		return nil, fmt.Errorf("SPECID needs a lot selector")
	}
	if method == lotSPECID && len(candidates) > 1 && selector.cost == nil {
		return nil, fmt.Errorf("lot selector is ambiguous in %s", account)
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if method == lotHIFO {
			if !candidates[i].cost.Equal(candidates[j].cost) {
				return candidates[i].cost.GreaterThan(candidates[j].cost)
			}
		}
		if candidates[i].date != candidates[j].date {
			if method == lotLIFO {
				return candidates[i].date > candidates[j].date
			}
			return candidates[i].date < candidates[j].date
		}
		if candidates[i].label != candidates[j].label {
			if method == lotLIFO {
				return candidates[i].label > candidates[j].label
			}
			return candidates[i].label < candidates[j].label
		}
		return candidates[i].acquired < candidates[j].acquired
	})

	remaining := quantity
	var selected []*heldLot
	for _, lot := range candidates {
		if remaining.IsZero() {
			break
		}
		take := lot.quantity
		if take.GreaterThan(remaining) {
			take = remaining
		}
		fragment := *lot
		originalQuantity := lot.quantity
		lotBasis := lot.totalBasis()
		if take.Equal(originalQuantity) {
			fragment.totalCost = lotBasis
			lot.totalCost = decimal.Zero
		} else {
			fragment.totalCost = lotBasis.Mul(take).DivRound(originalQuantity, 255)
			lot.totalCost = lotBasis.Sub(fragment.totalCost)
		}
		fragment.quantity = take
		selected = append(selected, &fragment)
		lot.quantity = originalQuantity.Sub(take)
		remaining = remaining.Sub(take)
	}
	if !remaining.IsZero() {
		return nil, fmt.Errorf("not enough lots in %s for %s", account, commodity)
	}
	s.pruneLots(commodity)
	return selected, nil
}

func (s *lotState) pruneLots(commodity string) {
	lots := s.lots[commodity]
	kept := lots[:0]
	for _, lot := range lots {
		if lot.quantity.IsPositive() {
			kept = append(kept, lot)
		}
	}
	s.lots[commodity] = kept
}

func lotAccount(account string) string {
	if index := strings.LastIndexByte(account, ':'); index >= 0 && strings.HasPrefix(account[index+1:], "{") {
		return account[:index]
	}
	return account
}

func lotDateString(date ast.Date) string {
	return fmt.Sprintf("%04d-%02d-%02d", date.Year, date.Month, date.Day)
}
