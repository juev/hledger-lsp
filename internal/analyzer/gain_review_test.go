package analyzer

import (
	"fmt"
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/target"
)

func TestGainReviewConversionGainsStaySeparatePerCommodity(t *testing.T) {
	const prefix = `commodity AAPL  ; lots:
commodity BOND  ; lots:
account revenues:gain  ; type: G
2026-01-01 buy
    assets:aapl  10 AAPL @@ $100
    assets:cash
2026-01-01 buyb
    assets:bond  10 BOND @@ 70 EUR
    assets:cash2
2026-01-02 sell
    assets:aapl  -10 AAPL @@ $105
    equity:conversion  10 AAPL
    equity:conversion  $-100
    assets:cash  $105
    assets:bond  -10 BOND @@ 77 EUR
    equity:conversion  10 BOND
    equity:conversion  -70 EUR
    assets:cash2  77 EUR
`
	opts := JournalCheckOptions{Target: target.V201}

	t.Run("written", func(t *testing.T) {
		resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: prefix +
			"    revenues:gain  $-5\n    revenues:gain  -7 EUR\n"})
		assert.Empty(t, CheckJournalBalanceWithLots(resolved, decimal.Zero, opts))
	})

	t.Run("inferred", func(t *testing.T) {
		resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: prefix +
			"    revenues:gain\n"})
		assert.Empty(t, CheckJournalBalanceWithLots(resolved, decimal.Zero, opts))
		postings := FinalizeJournalLots(resolved, opts)[2].Transaction.Postings
		gains := map[string]string{}
		for _, posting := range postings {
			if posting.Account.GetResolvedName() == "revenues:gain" {
				require.NotNil(t, posting.Amount, "gain posting was not filled")
				gains[posting.Amount.Commodity.Symbol] = posting.Amount.Quantity.String()
			}
		}
		assert.Equal(t, map[string]string{"$": "-5", "EUR": "-7"}, gains)
	})

	t.Run("one currency wrong", func(t *testing.T) {
		resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: prefix +
			"    revenues:gain  $-5\n    revenues:gain  -6 EUR\n"})
		assert.Contains(t, codesOf(CheckJournalBalanceWithLots(resolved, decimal.Zero, opts)), CodeLotGainMismatch)
	})
}

func TestGainReviewUnpricedConversionGainValidation(t *testing.T) {
	const input = `commodity AAPL  ; lots:
account revenues:gain  ; type: G
2026-01-01 buy
    assets:aapl  10 AAPL @@ $100
    assets:cash
2026-01-02 sell
    assets:aapl  -10 AAPL
    equity:conversion  10 AAPL
    equity:conversion  $-100
    assets:cash  %s
%s`
	opts := JournalCheckOptions{Target: target.V201}

	t.Run("wrong written gain", func(t *testing.T) {
		resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: fmt.Sprintf(input, "$130", "    revenues:gain  $-30\n")})
		assert.Contains(t, codesOf(CheckJournalBalanceWithLots(resolved, decimal.Zero, opts)), CodeLotGainMismatch)
	})

	t.Run("elided gain at cost", func(t *testing.T) {
		resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: fmt.Sprintf(input, "$100", "    revenues:gain\n")})
		assert.Empty(t, CheckJournalBalanceWithLots(resolved, decimal.Zero, opts))
	})
}

func TestGainReviewTotalCostGainIsExact(t *testing.T) {
	const input = `commodity A  ; lots:
account revenues:gain  ; type: G
2026-01-01 buy
    assets:a  3 A @ $1
    assets:cash
2026-01-02 sell
    assets:a  -3 A @@ $10
    equity:conversion  3 A
    equity:conversion  $-3
    assets:cash  $10
    revenues:gain
`
	resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: input})
	opts := JournalCheckOptions{Target: target.V201}
	assert.Empty(t, CheckJournalBalanceWithLots(resolved, decimal.Zero, opts))

	postings := FinalizeJournalLots(resolved, opts)[1].Transaction.Postings
	var gain *decimal.Decimal
	for i := range postings {
		if postings[i].Account.GetResolvedName() == "revenues:gain" {
			require.NotNil(t, postings[i].Amount)
			gain = &postings[i].Amount.Quantity
		}
	}
	require.NotNil(t, gain)
	assert.Equal(t, "-7", gain.String())
}

func TestGainReviewMissingGainAndCashIsMultipleInferred(t *testing.T) {
	const input = `commodity AAPL  ; lots:
account revenues:gain  ; type: G
2026-01-01 buy
    assets:aapl  10 AAPL @@ $1000
    assets:cash
2026-01-02 sell
    assets:aapl  -4 AAPL @@ $600
    equity:conversion  4 AAPL
    equity:conversion  $-400
    assets:cash
    revenues:gain
`
	resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: input})
	opts := JournalCheckOptions{Target: target.V201}
	diagnostics := CheckJournalBalanceWithLots(resolved, decimal.Zero, opts)
	assert.Contains(t, codesOf(diagnostics), CodeMultipleInferred)

	postings := FinalizeJournalLots(resolved, opts)[1].Transaction.Postings
	for _, account := range []string{"assets:cash", "revenues:gain"} {
		posting := postingIn(t, postings, account)
		assert.Nil(t, posting.Amount, "%s should stay unfilled", account)
	}
}

func TestGainReviewConversionBasisPrecisionBoundary(t *testing.T) {
	const input = `commodity AAA  ; lots:
account revenues:gain  ; type: G
2026-01-01 buy
    assets:stock  1 AAA @ $%s
    assets:cash
2026-01-02 sell
    assets:stock  -1 AAA @@ $15
    equity:conversion  1 AAA
    equity:conversion  $-10
    assets:cash  $15
    revenues:gain
`
	opts := JournalCheckOptions{Target: target.V201}
	for _, tc := range []struct {
		basis string
		code  string
	}{
		{"9.9", CodeLotBasisMismatch},
		{"10", ""},
		{"10.1", CodeLotBasisMismatch},
	} {
		t.Run(tc.basis, func(t *testing.T) {
			resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: fmt.Sprintf(input, tc.basis)})
			diagnostics := CheckJournalBalanceWithLots(resolved, decimal.Zero, opts)
			if tc.code == "" {
				assert.Empty(t, diagnostics)
				return
			}
			assert.Contains(t, codesOf(diagnostics), tc.code)
		})
	}
}
