package analyzer

import (
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/target"
)

func checkLots(t *testing.T, content string) []SourcedDiagnostic {
	t.Helper()
	resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: content})
	return CheckJournalBalanceWithLots(resolved, decimal.Zero, JournalCheckOptions{Target: target.V2})
}

func TestLots_LotfulCommodityDeclaration(t *testing.T) {
	resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: "commodity 1.00 AAPL  ; lots:\n"})
	state := newLotState(resolved)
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
