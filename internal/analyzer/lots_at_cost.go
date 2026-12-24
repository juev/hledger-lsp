package analyzer

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/shopspring/decimal"

	"github.com/juev/hledger-lsp/internal/ast"
	"github.com/juev/hledger-lsp/internal/target"
)

// atCostFragment is one selected lot portion of an unpriced disposal.
type atCostFragment struct {
	quantity      decimal.Decimal
	unitCost      decimal.Decimal
	costCommodity string
}

// atCostReceipt is one non-lot posting receiving disposed units at cost basis.
type atCostReceipt struct {
	account   string
	commodity string
	quantity  decimal.Decimal
}

// atCostAllocation is the total cost basis assigned to one receiving posting.
type atCostAllocation struct {
	totalCost     decimal.Decimal
	costCommodity string
}

// atCostAllocationError reports a receiving posting whose pieces come from lots
// with different cost currencies. One posting can carry only one cost.
type atCostAllocationError struct {
	receipt         int
	account         string
	commodity       string
	costCommodities []string
}

func (e *atCostAllocationError) Error() string {
	return fmt.Sprintf("%s receives %s without a price,\n"+
		"so it is recorded at the cost basis of the lots it receives;\n"+
		"but their bases are in different commodities (%s), and a posting can have only one cost.\n"+
		"Please write the price of this disposal (with @ or @@).",
		e.account, e.commodity, strings.Join(e.costCommodities, ", "))
}

// allocateAtCost distributes disposal fragments across receiving postings in
// posting order, splitting a fragment at receipt boundaries. It returns each
// receipt's exact total basis and does not mutate its inputs.
func allocateAtCost(fragments []atCostFragment, receipts []atCostReceipt) ([]atCostAllocation, error) {
	queue := append([]atCostFragment(nil), fragments...)
	allocations := make([]atCostAllocation, 0, len(receipts))
	for receiptIndex, receipt := range receipts {
		if !receipt.quantity.IsPositive() {
			return nil, fmt.Errorf("%s receives %s with a non-positive quantity", receipt.account, receipt.commodity)
		}
		remaining := receipt.quantity
		total := decimal.Zero
		commodity := ""
		seen := make(map[string]bool)
		for remaining.IsPositive() && len(queue) > 0 {
			fragment := &queue[0]
			take := fragment.quantity
			if take.GreaterThan(remaining) {
				take = remaining
			}
			seen[fragment.costCommodity] = true
			if commodity == "" {
				commodity = fragment.costCommodity
			}
			total = total.Add(take.Mul(fragment.unitCost))
			fragment.quantity = fragment.quantity.Sub(take)
			remaining = remaining.Sub(take)
			if !fragment.quantity.IsPositive() {
				queue = queue[1:]
			}
		}
		if remaining.IsPositive() {
			return nil, fmt.Errorf("%s receives %s without enough disposal fragments", receipt.account, receipt.commodity)
		}
		if len(seen) > 1 {
			commodities := make([]string, 0, len(seen))
			for symbol := range seen {
				commodities = append(commodities, symbol)
			}
			sort.Strings(commodities)
			return nil, &atCostAllocationError{
				receipt:         receiptIndex,
				account:         receipt.account,
				commodity:       receipt.commodity,
				costCommodities: commodities,
			}
		}
		allocations = append(allocations, atCostAllocation{totalCost: total, costCommodity: commodity})
	}
	if len(queue) > 0 {
		return nil, fmt.Errorf("unallocated disposal fragments remain")
	}
	return allocations, nil
}

// inKindOutflowPlan connects the unpriced long-lot disposals of one commodity
// to the non-lot postings receiving the same total quantity.
type inKindOutflowPlan struct {
	commodity  string
	disposals  []int
	receipts   []int
	receiptQty map[int]decimal.Decimal
	fragments  map[int][]atCostFragment
	failed     bool
}

type inKindOutflowState struct {
	plans    []*inKindOutflowPlan
	sources  map[int]*inKindOutflowPlan
	receipts map[int]bool
}

func (s *lotState) holdsLots(account string) bool {
	base := lotAccount(account)
	return s.accountTypes.LotDirection(base) != LotDirectionNone && !s.optedOut(account)
}

func (s *lotState) isGainAccount(account string) bool {
	return s.accountTypes.Type(lotAccount(account)) == AccountTypeGain
}

func (s *lotState) lotPostingRelevant(p *ast.Posting) bool {
	if p.Amount == nil {
		return false
	}
	return s.isLotful(p.Amount.Commodity.Symbol) || hasLotBasis(p) || s.hasLotSubaccount(p)
}

func (s *lotState) inKindOutflowState(tx *ast.Transaction, transfers map[int]bool) *inKindOutflowState {
	if tx == nil {
		return nil
	}
	elided := make([]int, 0, 1)
	residuals := make(map[string]decimal.Decimal)
	for i := range tx.Postings {
		p := &tx.Postings[i]
		if p.Virtual != ast.VirtualNone {
			continue
		}
		if p.Amount == nil {
			if p.BalanceAssertion == nil {
				elided = append(elided, i)
			}
			continue
		}
		commodity := p.Amount.Commodity.Symbol
		residuals[commodity] = residuals[commodity].Add(p.Amount.Quantity)
	}

	var order []string
	disposals := make(map[string][]int)
	receipts := make(map[string][]int)
	receiptQty := make(map[string]map[int]decimal.Decimal)
	for i := range tx.Postings {
		p := &tx.Postings[i]
		if p.Virtual != ast.VirtualNone || p.Amount == nil || p.Amount.Quantity.IsZero() || transfers[i] {
			continue
		}
		account := p.Account.GetResolvedName()
		commodity := p.Amount.Commodity.Symbol
		if p.Amount.Quantity.IsNegative() && p.Cost == nil &&
			s.holdsLots(account) && s.accountTypes.LotDirection(lotAccount(account)) == LotDirectionLong &&
			!isConversionAccount(s.accountTypes, account) && !s.isGainAccount(account) && s.lotPostingRelevant(p) {
			if _, seen := disposals[commodity]; !seen {
				order = append(order, commodity)
			}
			disposals[commodity] = append(disposals[commodity], i)
			continue
		}
		if p.Amount.Quantity.IsPositive() && p.Cost == nil && !hasLotBasis(p) &&
			!s.holdsLots(account) && !isConversionAccount(s.accountTypes, account) && !s.isGainAccount(account) {
			if _, seen := receipts[commodity]; !seen {
				receiptQty[commodity] = make(map[int]decimal.Decimal)
			}
			receipts[commodity] = append(receipts[commodity], i)
			receiptQty[commodity][i] = p.Amount.Quantity
		}
	}

	if len(elided) == 1 {
		e := elided[0]
		p := &tx.Postings[e]
		account := p.Account.GetResolvedName()
		if p.Cost == nil && !hasLotBasis(p) &&
			!s.holdsLots(account) && !isConversionAccount(s.accountTypes, account) && !s.isGainAccount(account) {
			for _, commodity := range order {
				quantity := residuals[commodity].Neg()
				if !quantity.IsPositive() {
					continue
				}
				otherCommodity := false
				for symbol, total := range residuals {
					if symbol != commodity && !total.IsZero() {
						otherCommodity = true
						break
					}
				}
				if otherCommodity {
					continue
				}
				if receiptQty[commodity] == nil {
					receiptQty[commodity] = make(map[int]decimal.Decimal)
				}
				receipts[commodity] = append(receipts[commodity], e)
				receiptQty[commodity][e] = quantity
				break
			}
		}
	}

	state := &inKindOutflowState{
		sources:  make(map[int]*inKindOutflowPlan),
		receipts: make(map[int]bool),
	}
	for _, commodity := range order {
		sourceIndexes := disposals[commodity]
		receiptIndexes := receipts[commodity]
		if len(sourceIndexes) == 0 || len(receiptIndexes) == 0 {
			continue
		}
		sort.Ints(receiptIndexes)
		totalDisposed := decimal.Zero
		for _, index := range sourceIndexes {
			totalDisposed = totalDisposed.Add(tx.Postings[index].Amount.Quantity.Abs())
		}
		totalReceived := decimal.Zero
		for _, index := range receiptIndexes {
			totalReceived = totalReceived.Add(receiptQty[commodity][index])
		}
		if !totalReceived.IsPositive() || !totalReceived.Equal(totalDisposed) {
			continue
		}
		plan := &inKindOutflowPlan{
			commodity:  commodity,
			disposals:  sourceIndexes,
			receipts:   receiptIndexes,
			receiptQty: receiptQty[commodity],
			fragments:  make(map[int][]atCostFragment),
		}
		for _, index := range receiptIndexes {
			state.receipts[index] = true
		}
		for _, index := range sourceIndexes {
			state.sources[index] = plan
		}
		state.plans = append(state.plans, plan)
	}
	if len(state.plans) == 0 {
		return nil
	}
	return state
}

func (s *lotState) applyInKindOutflows(tx *ast.Transaction, state *inKindOutflowState, remap map[int]int) {
	if state == nil || s.version != target.V201 {
		// hledger 2.0 consumes the lots without adding cost to the postings.
		return
	}
	indexOf := func(original int) int {
		if remap == nil {
			return original
		}
		return remap[original] // Plans exclude gain postings, so none is removed.
	}
	replacements := make(map[int]ast.Posting)
	var appended []ast.Posting
	var appendedGroups []int
	for _, plan := range state.plans {
		if plan.failed || len(plan.fragments) != len(plan.disposals) {
			continue
		}
		var fragments []atCostFragment
		for _, index := range plan.disposals {
			fragments = append(fragments, plan.fragments[index]...)
		}
		receipts := make([]atCostReceipt, len(plan.receipts))
		for i, index := range plan.receipts {
			receipts[i] = atCostReceipt{
				account:   tx.Postings[indexOf(index)].Account.GetResolvedName(),
				commodity: plan.commodity,
				quantity:  plan.receiptQty[index],
			}
		}
		allocations, err := allocateAtCost(fragments, receipts)
		if err != nil {
			if allocationErr, ok := errors.AsType[*atCostAllocationError](err); ok {
				index := indexOf(plan.receipts[allocationErr.receipt])
				s.addDiagnostic("", postingRange(&tx.Postings[index]), CodeLotMissingCost, err.Error(), nil)
			} else {
				s.addDiagnostic("", tx.Range, CodeLotMissingCost, err.Error(), nil)
			}
			continue
		}

		for i, index := range plan.receipts {
			posting := &tx.Postings[indexOf(index)]
			allocation := allocations[i]
			if posting.Amount == nil {
				commodity := tx.Postings[indexOf(plan.disposals[0])].Amount.Commodity
				posting.Amount = &ast.Amount{Quantity: plan.receiptQty[index], Commodity: commodity}
			}
			posting.Cost = &ast.Cost{
				Amount:  ast.Amount{Quantity: allocation.totalCost, Commodity: ast.Commodity{Symbol: allocation.costCommodity}},
				IsTotal: true,
			}
		}

		for _, index := range plan.disposals {
			newIndex := indexOf(index)
			fragments := plan.fragments[index]
			if len(fragments) == 0 {
				continue
			}
			var commodities []string
			groups := make(map[string][]atCostFragment)
			for _, fragment := range fragments {
				if _, seen := groups[fragment.costCommodity]; !seen {
					commodities = append(commodities, fragment.costCommodity)
				}
				groups[fragment.costCommodity] = append(groups[fragment.costCommodity], fragment)
			}
			posting := &tx.Postings[newIndex]
			if len(commodities) == 1 {
				total := decimal.Zero
				for _, fragment := range fragments {
					total = total.Add(fragment.quantity.Mul(fragment.unitCost))
				}
				if len(fragments) == 1 {
					posting.Cost = &ast.Cost{
						Amount:  ast.Amount{Quantity: fragments[0].unitCost, Commodity: ast.Commodity{Symbol: fragments[0].costCommodity}},
						IsTotal: false,
					}
				} else {
					posting.Cost = &ast.Cost{
						Amount:  ast.Amount{Quantity: total, Commodity: ast.Commodity{Symbol: fragments[0].costCommodity}},
						IsTotal: true,
					}
				}
				continue
			}
			split := make([]ast.Posting, 0, len(commodities))
			for commodityIndex, commodity := range commodities {
				group := groups[commodity]
				quantity := decimal.Zero
				total := decimal.Zero
				for _, fragment := range group {
					quantity = quantity.Add(fragment.quantity)
					total = total.Add(fragment.quantity.Mul(fragment.unitCost))
				}
				clone := *posting
				if posting.Amount != nil {
					amount := *posting.Amount
					amount.Quantity = quantity.Neg()
					clone.Amount = &amount
				}
				if posting.LotPrice != nil {
					lot := *posting.LotPrice
					if lot.Cost != nil {
						cost := *lot.Cost
						lot.Cost = &cost
					}
					clone.LotPrice = &lot
				}
				clone.Cost = &ast.Cost{
					Amount:  ast.Amount{Quantity: total, Commodity: ast.Commodity{Symbol: commodity}},
					IsTotal: true,
				}
				if commodityIndex > 0 {
					// Only the base posting carries the assertion; the evaluator
					// applies all grouped fragments before checking it once.
					clone.BalanceAssertion = nil
				}
				split = append(split, clone)
			}
			replacements[newIndex] = split[0]
			for _, extra := range split[1:] {
				appended = append(appended, extra)
				appendedGroups = append(appendedGroups, newIndex)
			}
		}
	}
	if len(replacements) == 0 && len(appended) == 0 {
		return
	}
	oldGroups := s.currentGroups
	if len(oldGroups) != len(tx.Postings) {
		oldGroups = make([]int, len(tx.Postings))
		for i := range oldGroups {
			oldGroups[i] = i
		}
	}
	postings := make([]ast.Posting, 0, len(tx.Postings)+len(appended))
	groups := make([]int, 0, len(tx.Postings)+len(appended))
	for i := range tx.Postings {
		if replacement, ok := replacements[i]; ok {
			postings = append(postings, replacement)
		} else {
			postings = append(postings, tx.Postings[i])
		}
		groups = append(groups, oldGroups[i])
	}
	for i, extra := range appended {
		postings = append(postings, extra)
		groups = append(groups, appendedGroups[i])
	}
	tx.Postings = postings
	s.currentGroups = groups
}
