package analyzer

import (
	"strings"
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/ast"
	"github.com/juev/hledger-lsp/internal/target"
)

const inKindCase94 = `commodity FOO  ; lots:
account revenues:gain  ; type: G

2018-01-01 buy
    assets:cash       $-100
    assets:ex1        FOO 0.1 @ $1000

2018-01-02 buy
    assets:cash       $-110
    assets:ex1        FOO 0.1 @ $1100

2018-02-01 a gift
    assets:ex1        FOO -0.01
    expenses:gifts

2018-02-02 a fee and a gift, from two lots
    assets:ex1        FOO -0.11
    expenses:fees     FOO  0.08
    expenses:gifts    FOO  0.03

2018-02-03 a sale
    assets:ex1        FOO -0.01 @ $1200
    assets:cash
`

func postingIn(t *testing.T, postings []ast.Posting, account string) ast.Posting {
	t.Helper()
	for _, posting := range postings {
		if posting.Account.GetResolvedName() == account {
			return posting
		}
	}
	t.Fatalf("no posting for account %s in %#v", account, postings)
	return ast.Posting{}
}

func requireCost(t *testing.T, posting ast.Posting, quantity, commodity string, total bool) {
	t.Helper()
	require.NotNil(t, posting.Cost, "posting %s has no cost", posting.Account.GetResolvedName())
	assert.True(t, decimal.RequireFromString(quantity).Equal(posting.Cost.Amount.Quantity),
		"cost of %s = %s, want %s", posting.Account.GetResolvedName(), posting.Cost.Amount.Quantity, quantity)
	assert.Equal(t, commodity, posting.Cost.Amount.Commodity.Symbol)
	assert.Equal(t, total, posting.Cost.IsTotal)
}

func TestLots_InKindOutflowAtCostAllocatesSequentialLots(t *testing.T) {
	resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: inKindCase94})
	original := resolved.TransactionsWithSource()
	require.Nil(t, original[2].Transaction.Postings[1].Amount)
	require.Nil(t, original[3].Transaction.Postings[0].Cost)

	diagnostics := CheckJournalBalanceWithLots(resolved, decimal.Zero, JournalCheckOptions{Target: target.V201})
	assert.Empty(t, diagnostics)

	final := FinalizeJournalLots(resolved, JournalCheckOptions{Target: target.V201})
	require.Len(t, final, 5)

	gift := final[2].Transaction.Postings
	source := postingIn(t, gift, "assets:ex1")
	requireCost(t, source, "1000", "$", false)
	receiver := postingIn(t, gift, "expenses:gifts")
	require.NotNil(t, receiver.Amount)
	assert.True(t, decimal.RequireFromString("0.01").Equal(receiver.Amount.Quantity))
	assert.Equal(t, "FOO", receiver.Amount.Commodity.Symbol)
	requireCost(t, receiver, "10", "$", true)

	split := final[3].Transaction.Postings
	requireCost(t, postingIn(t, split, "assets:ex1"), "112", "$", true)
	requireCost(t, postingIn(t, split, "expenses:fees"), "80", "$", true)
	requireCost(t, postingIn(t, split, "expenses:gifts"), "32", "$", true)

	sale := final[4].Transaction.Postings
	gain := postingIn(t, sale, "revenues:gain")
	require.NotNil(t, gain.Amount)
	assert.True(t, decimal.RequireFromString("-1").Equal(gain.Amount.Quantity))
	assert.Equal(t, "$", gain.Amount.Commodity.Symbol)

	// Finalization works on analyzer-owned copies; the resolved source stays as read.
	assert.Nil(t, original[2].Transaction.Postings[1].Amount)
	assert.Nil(t, original[3].Transaction.Postings[0].Cost)
}

func TestLots_InKindOutflowToLotsNoneWallet(t *testing.T) {
	content := `commodity FOO  ; lots: FIFO
account assets:broker  ; type: A
account assets:wallet  ; type: A, lots: NONE

2026-01-01
    assets:cash  $-100
    assets:broker  10 FOO @ $10

2026-02-01 move
    assets:broker  -2 FOO
    assets:wallet  2 FOO
`
	resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: content})
	diagnostics := CheckJournalBalanceWithLots(resolved, decimal.Zero, JournalCheckOptions{Target: target.V201})
	assert.Empty(t, diagnostics)

	final := FinalizeJournalLots(resolved, JournalCheckOptions{Target: target.V201})
	require.Len(t, final, 2)
	postings := final[1].Transaction.Postings
	requireCost(t, postingIn(t, postings, "assets:broker"), "10", "$", false)
	requireCost(t, postingIn(t, postings, "assets:wallet"), "20", "$", true)
	for _, posting := range postings {
		assert.NotEqual(t, AccountTypeGain, NewAccountTypes(resolved).Type(posting.Account.GetResolvedName()))
	}
}

func TestLots_ExplicitGiftToExpenseIsAtCostNotTransfer(t *testing.T) {
	content := `commodity FOO  ; lots: FIFO

2026-01-01 buy
    assets:cash     $-100
    assets:broker   10 FOO @ $10

2026-02-01 gift
    assets:broker   -2 FOO
    expenses:gifts   2 FOO
`
	resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: content})
	diagnostics := CheckJournalBalanceWithLots(resolved, decimal.Zero, JournalCheckOptions{Target: target.V201})
	assert.Empty(t, diagnostics)

	final := FinalizeJournalLots(resolved, JournalCheckOptions{Target: target.V201})
	require.Len(t, final, 2)
	postings := final[1].Transaction.Postings
	requireCost(t, postingIn(t, postings, "assets:broker"), "10", "$", false)
	requireCost(t, postingIn(t, postings, "expenses:gifts"), "20", "$", true)
}

func TestLots_InKindOutflowRejectsMixedBasisCurrencies(t *testing.T) {
	content := `commodity FOO  ; lots: FIFO

2026-01-01 buy1
    assets:broker   5 FOO @ $10
    assets:cash     $-50

2026-01-02 buy2
    assets:broker   5 FOO @ EUR 12
    assets:cash     EUR -60

2026-02-01 gift
    assets:broker  -6 FOO
    expenses:gifts  6 FOO
`
	resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: content})
	diagnostics := CheckJournalBalanceWithLots(resolved, decimal.Zero, JournalCheckOptions{Target: target.V201})
	require.NotEmpty(t, diagnostics)
	assert.Contains(t, codesOf(diagnostics), CodeLotMissingCost)
	assert.Contains(t, diagnostics[0].Message, "different commodities")
	assert.Contains(t, diagnostics[0].Message, "$")
	assert.Contains(t, diagnostics[0].Message, "EUR")
	assert.Contains(t, diagnostics[0].Message, "@ or @@")

	split := strings.Replace(content, "    expenses:gifts  6 FOO", "    expenses:gifts  5 FOO\n    expenses:fees  1 FOO", 1)
	resolved = resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: split})
	opts := JournalCheckOptions{Target: target.V201}
	assert.Empty(t, CheckJournalBalanceWithLots(resolved, decimal.Zero, opts))
	postings := FinalizeJournalLots(resolved, opts)[2].Transaction.Postings
	requireCost(t, postingIn(t, postings, "expenses:gifts"), "50", "$", true)
	requireCost(t, postingIn(t, postings, "expenses:fees"), "12", "EUR", true)
}

func TestAllocateAtCost_SplitsFragmentsAcrossReceiptsInOrder(t *testing.T) {
	fragments := []atCostFragment{
		{quantity: decimal.RequireFromString("2"), unitCost: decimal.RequireFromString("10"), costCommodity: "$"},
		{quantity: decimal.RequireFromString("2"), unitCost: decimal.RequireFromString("20"), costCommodity: "$"},
	}
	original := append([]atCostFragment(nil), fragments...)
	receipts := []atCostReceipt{
		{account: "expenses:a", commodity: "FOO", quantity: decimal.RequireFromString("1")},
		{account: "expenses:b", commodity: "FOO", quantity: decimal.RequireFromString("3")},
	}
	allocations, err := allocateAtCost(fragments, receipts)
	require.NoError(t, err)
	require.Len(t, allocations, 2)
	assert.True(t, decimal.RequireFromString("10").Equal(allocations[0].totalCost))
	assert.Equal(t, "$", allocations[0].costCommodity)
	assert.True(t, decimal.RequireFromString("50").Equal(allocations[1].totalCost))
	assert.Equal(t, "$", allocations[1].costCommodity)
	assert.Equal(t, original, fragments)
}

func TestAllocateAtCost_RejectsMixedCostCommodities(t *testing.T) {
	fragments := []atCostFragment{
		{quantity: decimal.RequireFromString("2"), unitCost: decimal.RequireFromString("10"), costCommodity: "$"},
		{quantity: decimal.RequireFromString("2"), unitCost: decimal.RequireFromString("20"), costCommodity: "EUR"},
	}
	original := append([]atCostFragment(nil), fragments...)
	receipts := []atCostReceipt{
		{account: "expenses:gifts", commodity: "FOO", quantity: decimal.RequireFromString("3")},
	}
	_, err := allocateAtCost(fragments, receipts)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "expenses:gifts receives FOO without a price")
	assert.Contains(t, err.Error(), "different commodities ($, EUR)")
	assert.Equal(t, original, fragments)
}

func TestLots_InKindOutflowWithoutPricingKeepsTwoPointZeroBehavior(t *testing.T) {
	resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: inKindCase94})
	state := newLotState(resolved, target.V2)
	final := state.finalize(resolved.TransactionsWithSource())
	assert.Empty(t, state.diagnostics)
	assert.NotContains(t, state.inferredGains, 2)
	assert.NotContains(t, state.inferredGains, 3)
	for _, index := range []int{2, 3} {
		for _, posting := range final[index].Transaction.Postings {
			assert.Nil(t, posting.Cost)
		}
	}
}

func TestLots_InKindOutflowRejectsConversionAccountAsReceipt(t *testing.T) {
	content := `commodity FOO  ; lots: FIFO
account assets:broker  ; type: A

2026-01-01 buy
    assets:cash     $-100
    assets:broker   10 FOO @ $10

2026-02-01 conversion is not a receipt
    assets:broker   -2 FOO
    equity:conversion   2 FOO
`
	resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: content})
	diagnostics := CheckJournalBalanceWithLots(resolved, decimal.Zero, JournalCheckOptions{Target: target.V201})
	require.NotEmpty(t, diagnostics)
	assert.Contains(t, codesOf(diagnostics), CodeLotMissingCost)
}
