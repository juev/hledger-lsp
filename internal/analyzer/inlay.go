package analyzer

import (
	"github.com/shopspring/decimal"

	"github.com/juev/hledger-lsp/internal/ast"
	"github.com/juev/hledger-lsp/internal/include"
	"github.com/juev/hledger-lsp/internal/target"
)

// PostingEffect contains the facts derived while applying one posting. All map
// fields are owned by this result and may be safely changed by its caller.
type PostingEffect struct {
	TransactionIndex int
	PostingIndex     int
	InferredAmounts  map[string]decimal.Decimal
	// InferredZero holds the commodities of an inferred amount that balances to
	// zero in all of them, each at zero: hledger infers "0 EUR" there, while
	// InferredAmounts leaves zeros out. It is nil for every other posting.
	InferredZero     map[string]decimal.Decimal
	CostContribution map[string]decimal.Decimal
}

// CalculatePostingEffects derives posting facts in source order. Inferred amounts
// balance only real or balanced-virtual posting groups. A group with a balance
// assignment has none: what it infers depends on the balance before the
// transaction, which only a replay of the journal knows (see ReplayFor).
func CalculatePostingEffects(journal *ast.Journal) []PostingEffect {
	return CalculatePostingEffectsFor(target.V1, journal)
}

// CalculatePostingEffectsFor uses the target’s rules for inferring omitted amounts.
func CalculatePostingEffectsFor(version target.Target, journal *ast.Journal) []PostingEffect {
	return CalculateOccurrencePostingEffects(version, journal, &include.ResolvedJournal{Primary: journal}, 0)
}

// CalculateOccurrencePostingEffects uses the root's conversion accounts and
// lot history, while returning indices in the requested source journal.
func CalculateOccurrencePostingEffects(version target.Target, journal *ast.Journal, resolved *include.ResolvedJournal, occurrence include.OccurrenceID) []PostingEffect {
	if resolved == nil {
		return CalculatePostingEffectsFor(version, journal)
	}
	effects := make([]PostingEffect, 0)
	var types *AccountTypes
	type postingPreview struct {
		postings []ast.Posting
		groups   []int
		invalid  bool
	}
	var preview map[int]postingPreview
	if version.IsV2() {
		types = NewAccountTypes(resolved)
		preview = make(map[int]postingPreview)
		sourced := resolved.TransactionsWithSource()
		for i, tx := range sourced {
			if tx.OccurrenceID == occurrence && tx.Index < len(journal.Transactions) {
				sourced[i].Transaction = journal.Transactions[tx.Index]
			}
		}
		projection := conversionPreview(version, resolved, sourced)
		for i, tx := range projection.transactions {
			if tx.OccurrenceID == occurrence {
				preview[tx.Index] = postingPreview{postings: tx.Transaction.Postings, groups: projection.postingGroups[i], invalid: projection.invalidLots[i]}
			}
		}
	}

	for transactionIndex := range journal.Transactions {
		transaction := &journal.Transactions[transactionIndex]
		postings := transaction.Postings
		var groups []int
		p := preview[transactionIndex]
		if len(p.postings) >= len(postings) {
			postings = p.postings
			groups = p.groups
		}
		inferred := inferredAmountsByPosting(version, postings, types)
		dropAssignedGroups(postings, inferred)
		if p.invalid {
			inferred = nil
		}

		for postingIndex := range transaction.Postings {
			posting := &transaction.Postings[postingIndex]
			effect := PostingEffect{
				TransactionIndex: transactionIndex,
				PostingIndex:     postingIndex,
				InferredAmounts:  cloneAmounts(inferred[postingIndex]),
				CostContribution: previewCostContribution(postings, groups, postingIndex),
			}
			if !p.invalid && posting.Amount == nil && postingIndex < len(postings) && postings[postingIndex].Amount != nil {
				amount := postings[postingIndex].Amount
				effect.InferredAmounts = map[string]decimal.Decimal{amount.Commodity.Symbol: amount.Quantity}
				for i := len(transaction.Postings); i < len(groups); i++ {
					if extra := postings[i].Amount; groups[i] == postingIndex && extra != nil {
						effect.InferredAmounts[extra.Commodity.Symbol] = effect.InferredAmounts[extra.Commodity.Symbol].Add(extra.Quantity)
					}
				}
			}
			if amounts, ok := inferred[postingIndex]; ok && len(amounts) == 0 {
				effect.InferredZero = inferredZero(version, postings, postingIndex, types)
			}
			effects = append(effects, effect)
		}
	}

	return effects
}

// previewCostContribution sums the cost contributions of the finalized
// fragments that belong to one original posting.
func previewCostContribution(postings []ast.Posting, groups []int, postingIndex int) map[string]decimal.Decimal {
	if len(groups) != len(postings) || postingIndex < 0 || postingIndex >= len(postings) {
		if postingIndex >= 0 && postingIndex < len(postings) {
			return costContribution(&postings[postingIndex])
		}
		return make(map[string]decimal.Decimal)
	}
	contribution := make(map[string]decimal.Decimal)
	for index := range postings {
		if groups[index] != postingIndex {
			continue
		}
		for commodity, quantity := range costContribution(&postings[index]) {
			contribution[commodity] = contribution[commodity].Add(quantity)
		}
	}
	return contribution
}

func inferredAmountsByPosting(version target.Target, postings []ast.Posting, types *AccountTypes) map[int]map[string]decimal.Decimal {
	groups := [2][]int{}
	for index, posting := range postings {
		switch posting.Virtual {
		case ast.VirtualNone:
			groups[0] = append(groups[0], index)
		case ast.VirtualBalanced:
			groups[1] = append(groups[1], index)
		}
	}

	inferred := make(map[int]map[string]decimal.Decimal)
	for _, indexes := range groups {
		group := make([]ast.Posting, 0, len(indexes))
		for _, index := range indexes {
			group = append(group, postings[index])
		}
		_, amounts, ok := inferElidedAmounts(version, group, types)
		if !ok {
			continue
		}
		_, inferredIndex := countInferredPostings(group)
		inferred[indexes[inferredIndex]] = amounts
	}

	return inferred
}

// inferredZero returns the commodities of the balancing group of a posting whose
// inferred amount is zero, each at zero.
func inferredZero(version target.Target, postings []ast.Posting, posting int, types *AccountTypes) map[string]decimal.Decimal {
	groups := postingGroups(postings)
	group, ok := groupOf(groups, posting)
	if !ok {
		return nil
	}
	members := make([]ast.Posting, 0, len(groups[group]))
	for _, index := range groups[group] {
		members = append(members, postings[index])
	}
	zero := make(map[string]decimal.Decimal)
	for commodity := range sumByCommodityFor(version, members, types) {
		zero[commodity] = decimal.Zero
	}
	return zero
}

// dropAssignedGroups removes the inferred amounts of the groups that hold a
// balance assignment.
func dropAssignedGroups(postings []ast.Posting, inferred map[int]map[string]decimal.Decimal) {
	if len(inferred) == 0 {
		return
	}
	groups := postingGroups(postings)
	for _, group := range groups {
		for _, index := range group {
			if postings[index].Amount == nil && postings[index].BalanceAssertion != nil {
				for _, member := range group {
					delete(inferred, member)
				}
				break
			}
		}
	}
}

func costContribution(posting *ast.Posting) map[string]decimal.Decimal {
	if posting.Amount == nil || posting.Cost == nil {
		return make(map[string]decimal.Decimal)
	}
	return sumByCommodity([]ast.Posting{*posting})
}

// addPostingBalance adds one posting's explicit amount and any amount inferred
// for an elided posting to the running balances.
func addPostingBalance(balances AccountBalances, posting *ast.Posting, inferred map[string]decimal.Decimal) {
	if posting.Amount != nil {
		addAccountBalance(balances, posting.Account.GetResolvedName(), posting.Amount.Commodity.Symbol, posting.Amount.Quantity)
	}
	for commodity, quantity := range inferred {
		addAccountBalance(balances, posting.Account.GetResolvedName(), commodity, quantity)
	}
}

func addAccountBalance(balances AccountBalances, account, commodity string, quantity decimal.Decimal) {
	if balances[account] == nil {
		balances[account] = make(map[string]decimal.Decimal)
	}
	balances[account][commodity] = balances[account][commodity].Add(quantity)
}

func cloneAmounts(amounts map[string]decimal.Decimal) map[string]decimal.Decimal {
	cloned := make(map[string]decimal.Decimal, len(amounts))
	for commodity, quantity := range amounts {
		cloned[commodity] = quantity
	}
	return cloned
}
