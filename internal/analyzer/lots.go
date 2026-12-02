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
	acquired      int
}

type quantityAlias struct {
	canonical string
	factor    decimal.Decimal
}

type lotState struct {
	accountTypes  *AccountTypes
	gainAccount   string
	lotful        map[string]lotMethod
	accountLots   map[string]methodOrNone
	aliases       map[string]quantityAlias
	lots          map[string][]*heldLot
	nextOrder     int
	currentPath   string
	currentIndex  int
	diagnostics   []SourcedDiagnostic
	inferredGains map[int][]ast.Posting
	writtenGains  map[int][]ast.Posting
}

type methodOrNone struct {
	method lotMethod
	none   bool
}

func newLotState(resolved *include.ResolvedJournal) *lotState {
	state := &lotState{
		accountTypes:  NewAccountTypes(resolved),
		lotful:        make(map[string]lotMethod),
		accountLots:   make(map[string]methodOrNone),
		aliases:       make(map[string]quantityAlias),
		lots:          make(map[string][]*heldLot),
		inferredGains: make(map[int][]ast.Posting),
		writtenGains:  make(map[int][]ast.Posting),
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
	if opts.Target != target.V2 {
		return CheckJournalBalance(resolved, userTolerance, opts)
	}
	state := newLotState(resolved)
	balanceTx := state.finalize(sourced)
	// A standalone include does not know the lots acquired outside it. Its lot
	// stages still make the local transaction balance like hledger, but only the
	// root tree reports state-dependent lot verdicts.
	var diagnostics []SourcedDiagnostic
	if !opts.PartialContext {
		diagnostics = append(diagnostics, state.diagnostics...)
	}
	diagnostics = append(diagnostics, checkSourcedBalance(balanceTx, userTolerance, opts)...)
	return diagnostics
}

// FinalizeJournalLots returns analyzer-owned transactions with inferred gain
// postings. It is the lot-stage handoff for consumers that need the finalized
// journal, such as assert evaluation.
func FinalizeJournalLots(resolved *include.ResolvedJournal, opts JournalCheckOptions) []include.SourcedTransaction {
	if resolved == nil || opts.Target != target.V2 {
		return nil
	}
	state := newLotState(resolved)
	transactions := state.finalize(resolved.TransactionsWithSource())
	for i := range transactions {
		if gains := state.inferredGains[i]; len(gains) > 0 {
			transactions[i].Transaction.Postings = append(transactions[i].Transaction.Postings, gains...)
		}
		if gains := state.writtenGains[i]; len(gains) > 0 {
			transactions[i].Transaction.Postings = append(transactions[i].Transaction.Postings, gains...)
		}
	}
	return transactions
}

// finalize copies transactions, adds acquire costs inferred from lot basis,
// removes written gain postings from the balancing view, and replays lots.
func (s *lotState) finalize(sourced []include.SourcedTransaction) []include.SourcedTransaction {
	ordered := make([]int, len(sourced))
	for i := range ordered {
		ordered[i] = i
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		return compareDates(sourced[ordered[i]].Transaction.Date, sourced[ordered[j]].Transaction.Date) < 0
	})

	result := make([]include.SourcedTransaction, len(sourced))
	for i := range sourced {
		result[i] = sourced[i]
		result[i].Transaction = cloneTransaction(sourced[i].Transaction)
		stateConvertAliases(&result[i].Transaction, s.aliases)
	}
	accounts := make([]string, 0)
	for _, source := range result {
		for i := range source.Transaction.Postings {
			accounts = append(accounts, source.Transaction.Postings[i].Account.GetResolvedName())
		}
	}
	s.gainAccount = s.accountTypes.GainAccount(accounts)
	for _, index := range ordered {
		s.currentIndex = index
		s.processTransaction(&result[index].Transaction, result[index].Path)
	}
	return result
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
	}
}

type lotSelector struct {
	date  string
	label string
	cost  *ast.Amount
}

func (s *lotState) processTransaction(tx *ast.Transaction, path string) {
	s.currentPath = path
	type postingInfo struct {
		index       int
		absQty      decimal.Decimal
		commodity   string
		relevant    bool
		transferTo  int
		transferIdx int
	}

	var infos []postingInfo
	byKey := make(map[string][]int)
	for i := range tx.Postings {
		p := &tx.Postings[i]
		if p.Amount == nil || p.Virtual != ast.VirtualNone || p.Amount.Quantity.IsZero() {
			continue
		}
		commodity := p.Amount.Commodity.Symbol
		relevant := s.isLotful(commodity) || hasLotBasis(p) || s.hasLotSubaccount(p)
		if !relevant || s.optedOut(p.Account.GetResolvedName()) {
			continue
		}
		info := postingInfo{index: i, absQty: p.Amount.Quantity.Abs(), commodity: commodity, relevant: true, transferTo: -1, transferIdx: -1}
		infos = append(infos, info)
		key := commodity
		byKey[key] = append(byKey[key], len(infos)-1)
	}

	// Exact one-to-one transfer pairs: opposite signs, equal quantity, different
	// accounts, no transacted cost.
	for commodity, indexes := range byKey {
		_ = commodity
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
					break
				}
			}
		}
	}

	transferFragments := make(map[int][]heldLot)
	totalGain := decimal.Zero
	gainCommodity := ""
	gainPostings := make([]int, 0)
	disposed := false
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
		gain, commodity := s.dispose(tx, p, infos[pi].absQty)
		totalGain = totalGain.Add(gain)
		if commodity != "" {
			gainCommodity = commodity
		}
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

	// Remove written gain postings from the balance copy: hledger sets them
	// aside and validates their amount after lot matching.
	remove := make(map[int]bool, len(gainPostings))
	writtenGain := decimal.Zero
	for _, index := range gainPostings {
		p := &tx.Postings[index]
		s.writtenGains[s.currentIndex] = append(s.writtenGains[s.currentIndex], *p)
		if p.Amount != nil {
			writtenGain = writtenGain.Add(p.Amount.Quantity)
			if gainCommodity == "" {
				gainCommodity = p.Amount.Commodity.Symbol
			}
		}
		remove[index] = true
	}
	if disposed && gainCommodity != "" {
		expected := totalGain.Neg()
		if len(gainPostings) > 0 {
			if difference := writtenGain.Sub(expected); !difference.IsZero() {
				// hledger tolerates sub-ulp differences and corrects them. Keep this
				// exact check for now: the common paths write the same precision.
				s.addDiagnostic("", postingRange(&tx.Postings[gainPostings[0]]), CodeLotGainMismatch,
					fmt.Sprintf("realised gain %s %s does not match the calculated gain %s", writtenGain.String(), gainCommodity, expected.String()), nil)
			}
		} else if !expected.IsZero() {
			s.inferredGains[s.currentIndex] = []ast.Posting{{
				Account: ast.Account{Name: s.gain(), ResolvedName: s.gain()},
				Amount:  &ast.Amount{Quantity: expected, Commodity: ast.Commodity{Symbol: gainCommodity}},
				Range:   tx.Range,
			}}
		}
	}
	if len(remove) > 0 {
		postings := make([]ast.Posting, 0, len(tx.Postings)-len(remove))
		for index := range tx.Postings {
			if !remove[index] {
				postings = append(postings, tx.Postings[index])
			}
		}
		tx.Postings = postings
	}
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
			if basis.cost != nil {
				other, err := parser.ParseAmount(name.Cost, parser.AmountValidation{Target: target.V2})
				if err != nil || !other.Quantity.Equal(basis.cost.Quantity) || other.Commodity.Symbol != basis.cost.Commodity.Symbol {
					s.addDiagnostic("", postingRange(p), CodeLotBasisMismatch, "lot subaccount and amount annotation disagree", nil)
					return basis, false
				}
			} else {
				cost, err := parser.ParseAmount(name.Cost, parser.AmountValidation{Target: target.V2})
				if err != nil {
					s.addDiagnostic("", postingRange(p), CodeLotBasisMismatch, "invalid lot subaccount cost", nil)
					return basis, false
				}
				basis.cost = cost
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
	account := lotAccount(p.Account.GetResolvedName())
	if s.methodFor(account, p.Amount.Commodity.Symbol) == lotAVERAGE {
		cost = s.averageIn(account, p.Amount.Commodity.Symbol, quantity, cost)
	}
	s.addLot(heldLot{
		account:       account,
		commodity:     p.Amount.Commodity.Symbol,
		date:          date,
		label:         basis.label,
		quantity:      quantity,
		cost:          cost,
		costCommodity: costCommodity,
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

func (s *lotState) averageIn(account, commodity string, quantity, cost decimal.Decimal) decimal.Decimal {
	totalQty := decimal.Zero
	totalCost := decimal.Zero
	for _, lot := range s.lots[commodity] {
		if lot.account == account && lot.quantity.IsPositive() {
			totalQty = totalQty.Add(lot.quantity)
			totalCost = totalCost.Add(lot.quantity.Mul(lot.cost))
		}
	}
	if totalQty.Add(quantity).IsZero() {
		return cost
	}
	average := totalCost.Add(quantity.Mul(cost)).DivRound(totalQty.Add(quantity), 255)
	for _, lot := range s.lots[commodity] {
		if lot.account == account && lot.quantity.IsPositive() {
			lot.cost = average
		}
	}
	return average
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

func (s *lotState) dispose(tx *ast.Transaction, p *ast.Posting, quantity decimal.Decimal) (decimal.Decimal, string) {
	fragments, ok := s.reduceLots(p, quantity)
	if !ok {
		return decimal.Zero, ""
	}
	unit, costCommodity, hasCost := transactedUnit(p)
	if !hasCost {
		unit, costCommodity, hasCost = s.inferDisposalCost(tx, p)
	}
	if !hasCost {
		s.addDiagnostic("", postingRange(p), CodeLotMissingCost, "lot disposal has no transacted cost", nil)
		return decimal.Zero, ""
	}
	sign := decimal.NewFromInt(-1)
	if s.directionFor(p) == lotShort {
		sign = decimal.NewFromInt(1)
	}
	gain := decimal.Zero
	for _, lot := range fragments {
		gain = gain.Add(lot.quantity.Mul(lot.cost.Sub(unit)).Mul(sign))
	}
	return gain, costCommodity
}

func (s *lotState) inferDisposalCost(tx *ast.Transaction, disposal *ast.Posting) (decimal.Decimal, string, bool) {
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
	for symbol, total := range proceeds {
		if total.IsZero() {
			continue
		}
		unit := total.Neg().DivRound(disposal.Amount.Quantity, 255).Abs()
		return unit, symbol, true
	}
	return decimal.Zero, "", false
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
		fragment.quantity = take
		selected = append(selected, &fragment)
		lot.quantity = lot.quantity.Sub(take)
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
