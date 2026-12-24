package analyzer

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/include"
	"github.com/juev/hledger-lsp/internal/target"
)

func checkLots(t *testing.T, content string) []SourcedDiagnostic {
	t.Helper()
	resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: content})
	return CheckJournalBalanceWithLots(resolved, decimal.Zero, JournalCheckOptions{Target: target.V2})
}

func TestLots_LotfulCommodityDeclaration(t *testing.T) {
	resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: "commodity 1.00 AAPL  ; lots:\n"})
	state := newLotState(resolved, target.V2)
	assert.True(t, state.isLotful("AAPL"))
}

func TestLots_InferredGainPosting(t *testing.T) {
	resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: `commodity 1.00 AAPL  ; lots:
2026-01-01 buy
    assets:broker   10 AAPL {$50}
    assets:cash
2026-02-01 sell
    assets:broker   -10 AAPL @ $60
    assets:cash      $600
`})
	final := FinalizeJournalLots(resolved, JournalCheckOptions{Target: target.V2})
	require.Len(t, final, 2)
	postings := final[1].Transaction.Postings
	require.NotEmpty(t, postings)
	last := postings[len(postings)-1]
	require.NotNil(t, last.Amount)
	assert.Equal(t, "revenues:gain", last.Account.GetResolvedName())
	assert.Equal(t, "-100", last.Amount.Quantity.String())
}

func TestLots_AcquireSellAndWrittenGain(t *testing.T) {
	diagnostics := checkLots(t, `account assets:broker  ; type: A
account revenues:gain  ; type: G

2026-01-01 buy
    assets:broker   10 AAPL {$50}
    assets:cash

2026-02-01 sell
    assets:broker   -4 AAPL {$50} @ $60
    assets:cash     $240
    revenues:gain   $-40
`)
	assert.Empty(t, diagnostics)
}

func TestLots_InferDisposalCostExcludesTheGainPosting(t *testing.T) {
	diagnostics := checkLots(t, `commodity 1.00 AAPL  ; lots:
account revenues:gain  ; type: G
2026-01-01 buy
    assets:broker   10 AAPL {$50}
    assets:cash
2026-02-01 sell
    assets:broker   -10 AAPL
    assets:cash      $600
    revenues:gain    $-100
`)
	assert.Empty(t, diagnostics)
}

func TestLots_PartialContextSkipsStatefulDiagnostics(t *testing.T) {
	resolved := resolvedFromSourcesV2(t, journalSource{path: "/sell.journal", content: `commodity 1.00 AAPL  ; lots:
account revenues:gain  ; type: G
2026-02-01 sell
    assets:broker   -5 AAPL @ $60
    assets:cash      $300
    revenues:gain    $-50
`})
	diagnostics := CheckJournalBalanceWithLots(resolved, decimal.Zero, JournalCheckOptions{Target: target.V2, PartialContext: true})
	assert.Empty(t, diagnostics)
}

func TestLots_GainAccountOutsideADisposalStillBalances(t *testing.T) {
	diagnostics := checkLots(t, `account revenues:gain  ; type: G
2026-01-01 ordinary
    expenses:misc    $10
    revenues:gain   $-10
`)
	assert.Empty(t, diagnostics)
}

func TestLots_ZeroQuantityPostingDoesNotCrash(t *testing.T) {
	diagnostics := checkLots(t, `commodity 1.00 AAPL  ; lots:
2026-01-01 buy
    assets:broker   10 AAPL {$50}
    assets:cash
2026-02-01 zero
    assets:broker   0 AAPL
    assets:cash     5
    equity
`)
	for _, diagnostic := range diagnostics {
		assert.NotEqual(t, CodeLotInsufficient, diagnostic.Code)
		assert.NotEqual(t, CodeLotMissingCost, diagnostic.Code)
	}
}

func TestLots_InvalidLotsTagValues(t *testing.T) {
	cases := []string{
		"commodity 1.00 AAPL  ; lots: NONE\n",
		"account assets:broker  ; lots:\n",
		"account assets:broker  ; lots: BOGUS\n",
	}
	for _, input := range cases {
		diagnostics := checkLots(t, input)
		require.NotEmpty(t, diagnostics, input)
		assert.Contains(t, codesOf(diagnostics), CodeLotError, input)
	}
}

func TestLots_DisposalWithoutEnoughLots(t *testing.T) {
	diagnostics := checkLots(t, `account assets:broker  ; type: A
2026-01-01 buy
    assets:broker   10 AAPL {$50}
    assets:cash
2026-02-01 sell
    assets:broker   -15 AAPL {$50} @ $60
    assets:cash     $900
`)
	require.NotEmpty(t, diagnostics)
	assert.Contains(t, codesOf(diagnostics), CodeLotInsufficient)
}

func TestLots_WrittenGainMustMatch(t *testing.T) {
	diagnostics := checkLots(t, `account assets:broker  ; type: A
account revenues:gain  ; type: G
2026-01-01 buy
    assets:broker   10 AAPL {$50}
    assets:cash
2026-02-01 sell
    assets:broker   -4 AAPL {$50} @ $60
    assets:cash     $240
    revenues:gain   $-30
`)
	require.NotEmpty(t, diagnostics)
	assert.Contains(t, codesOf(diagnostics), CodeLotGainMismatch)
}

func TestLots_TransferPreservesLots(t *testing.T) {
	diagnostics := checkLots(t, `commodity 1.00 AAPL  ; lots:
account assets:broker  ; type: A
account assets:other  ; type: A
account revenues:gain  ; type: G
2026-01-01 buy
    assets:broker   10 AAPL {$50}
    assets:cash
2026-01-15 move
    assets:broker   -10 AAPL
    assets:other     10 AAPL
2026-02-01 sell
    assets:other    -10 AAPL @ $60
    assets:cash      $600
    revenues:gain    $-100
`)
	assert.Empty(t, diagnostics)
}

func TestLots_ShortPosition(t *testing.T) {
	diagnostics := checkLots(t, `commodity 1.00 AAPL  ; lots:
account liabilities:short  ; type: L
account revenues:gain  ; type: G
2026-01-01 short
    liabilities:short   -5 AAPL @ $60
    assets:cash          $300
2026-02-01 cover
    liabilities:short    5 AAPL @ $50
    assets:cash         $-250
    revenues:gain       $-50
`)
	assert.Empty(t, diagnostics)
}

func TestLots_ReductionMethods(t *testing.T) {
	fifo := checkLots(t, `commodity 1.00 AAPL  ; lots:
account assets:broker  ; type: A
account revenues:gain  ; type: G
2026-01-01 buy1
    assets:broker   5 AAPL {$10}
    assets:cash
2026-01-02 buy2
    assets:broker   5 AAPL {$20}
    assets:cash
2026-02-01 sell
    assets:broker   -5 AAPL @ $15
    assets:cash     $75
    revenues:gain   $-25
`)
	assert.Empty(t, fifo)

	lifo := checkLots(t, `commodity 1.00 AAPL  ; lots:
account assets:broker  ; type: A
account assets:broker  ; lots: LIFO
account revenues:gain  ; type: G
2026-01-01 buy1
    assets:broker   5 AAPL {$10}
    assets:cash
2026-01-02 buy2
    assets:broker   5 AAPL {$20}
    assets:cash
2026-02-01 sell
    assets:broker   -5 AAPL @ $15
    assets:cash     $75
    revenues:gain   $25
`)
	assert.Empty(t, lifo)
}

func TestLots_LotSubaccountCostUsesPostingContext(t *testing.T) {
	resolved := resolvedFromSourcesWithDirectives(t, target.V201,
		journalSource{path: "/main.journal", content: `decimal-mark .
2022-02-21
    assets:equity:{2022-02-21, INR 3,268}  ASIANPAINT 13 {INR 3268}
    equity:opening-balances
include sub.journal
`},
		journalSource{path: "/sub.journal", content: `decimal-mark ,
2026-01-15
    assets:broker:{2026-01-15, 1.500 EUR}  2 AAA
    equity:opening-balances
2026-01-16
    assets:broker:{2026-01-16, 1.500 EUR}  2 AAA {1501 EUR}
    equity:opening-balances
`},
	)
	state := newLotState(resolved, target.V201)
	diagnostics := CheckJournalBalanceWithLots(resolved, decimal.Zero, JournalCheckOptions{Target: target.V201})
	require.Len(t, diagnostics, 1, "%+v", diagnostics)
	assert.Equal(t, CodeLotBasisMismatch, diagnostics[0].Code)
	transactions := FinalizeJournalLots(resolved, JournalCheckOptions{Target: target.V201})
	require.Len(t, transactions, 3)
	for i, want := range []string{"3268", "1500"} {
		basis, ok := state.postingBasis(&transactions[i].Transaction.Postings[0])
		require.True(t, ok)
		require.NotNil(t, basis.cost)
		assert.Equal(t, want, basis.cost.Quantity.String())
	}
}

func TestLots_LotCostUsesCommodityStyleFromIncludeContext(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "main.journal")
	require.NoError(t, os.WriteFile(root, []byte("commodity INR 1,000.00\ninclude sub.journal\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sub.journal"), []byte(`2026-01-01
    assets:брокер:{2026-01-01, INR 3,268}  2 AAA
    equity
`), 0o600))
	for _, tc := range []struct {
		version target.Target
		cost    string
	}{{target.V2, "3.268"}, {target.V201, "3268"}} {
		loader := include.NewLoader()
		loader.SetTarget(tc.version)
		resolved, errs := loader.Load(root)
		require.Empty(t, errs)
		transactions := FinalizeJournalLots(resolved, JournalCheckOptions{Target: tc.version})
		require.Len(t, transactions, 1)
		cost := transactions[0].Transaction.Postings[0].Cost
		require.NotNil(t, cost, "target %s; diagnostics: %+v", tc.version, CheckJournalBalanceWithLots(resolved, decimal.Zero, JournalCheckOptions{Target: tc.version}))
		assert.Equal(t, tc.cost, cost.Amount.Quantity.String())
		assert.Equal(t, "INR", cost.Amount.Commodity.Symbol)
	}
}

func TestLots_LotSubaccountCost(t *testing.T) {
	diagnostics := checkLots(t, `commodity 1.00 AAPL  ; lots:
account assets:broker  ; type: A
account revenues:gain  ; type: G
2026-01-01 buy
    assets:broker:{2026-01-01, $50}   10 AAPL
    assets:cash
2026-02-01 sell
    assets:broker   -4 AAPL {$50} @ $60
    assets:cash     $240
    revenues:gain   $-40
`)
	assert.Empty(t, diagnostics)
}
