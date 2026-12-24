package analyzer

import (
	"fmt"
	"strings"
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/target"
)

func TestBasisFinalUnpricedConversionZeroExpectedGain(t *testing.T) {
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
    revenues:gain
`
	opts := JournalCheckOptions{Target: target.V201}

	t.Run("balanced zero gain", func(t *testing.T) {
		resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: fmt.Sprintf(input, "$100")})
		assert.Empty(t, CheckJournalBalanceWithLots(resolved, decimal.Zero, opts))

		postings := FinalizeJournalLots(resolved, opts)[1].Transaction.Postings
		gain := postingIn(t, postings, "revenues:gain")
		assert.Nil(t, gain.Amount)
	})

	t.Run("nonzero balance is a gain mismatch", func(t *testing.T) {
		resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: fmt.Sprintf(input, "$130")})
		diagnostics := CheckJournalBalanceWithLots(resolved, decimal.Zero, opts)
		assert.Contains(t, codesOf(diagnostics), CodeLotGainMismatch)

		postings := FinalizeJournalLots(resolved, opts)[1].Transaction.Postings
		gain := postingIn(t, postings, "revenues:gain")
		require.Nil(t, gain.Amount, "zero expected gain must not infer a nonzero gain")

		effects := CalculatePostingEffectsFor(target.V201, resolved.Primary)
		for _, effect := range effects {
			if effect.TransactionIndex != 1 {
				continue
			}
			assert.NotContains(t, effect.InferredAmounts, "$")
		}
	})
}

func TestBasisFinalUnpricedConversionUsesChronologicalAssignedDelta(t *testing.T) {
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
    revenues:gain
`
	opts := JournalCheckOptions{Target: target.V201}

	t.Run("assignment to zero leaves zero gain", func(t *testing.T) {
		resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: fmt.Sprintf(input, "= $0")})
		assert.Empty(t, CheckJournalBalanceWithLots(resolved, decimal.Zero, opts))
		gain := postingIn(t, FinalizeJournalLots(resolved, opts)[1].Transaction.Postings, "revenues:gain")
		assert.Nil(t, gain.Amount)
	})

	t.Run("assignment above prior balance rejects bogus gain", func(t *testing.T) {
		resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: fmt.Sprintf(input, "= $100")})
		diagnostics := CheckJournalBalanceWithLots(resolved, decimal.Zero, opts)
		assert.Contains(t, codesOf(diagnostics), CodeLotGainMismatch)
		require.NotEmpty(t, diagnostics)
		assert.Equal(t, CodeLotGainMismatch, diagnostics[0].Code)
		gain := postingIn(t, FinalizeJournalLots(resolved, opts)[1].Transaction.Postings, "revenues:gain")
		assert.Nil(t, gain.Amount)
		for _, effect := range CalculatePostingEffectsFor(target.V201, resolved.Primary) {
			if effect.TransactionIndex == 1 {
				assert.NotContains(t, effect.InferredAmounts, "$")
			}
		}
	})
}

func TestBasisFinalPricedAssignmentRejectsInferredGain(t *testing.T) {
	const input = `commodity AAPL  ; lots:
account revenues:gain  ; type: G
2026-01-01 buy
    assets:aapl  10 AAPL @@ $100
    assets:cash  $-50
    assets:bank  $-50
2026-01-02 sell
    assets:aapl  -10 AAPL
    equity:conversion  10 AAPL
    equity:conversion  $-100
    assets:cash  = $50 @ 2 EUR
    revenues:gain
`
	unitless := strings.Replace(strings.Replace(input, "    assets:cash  $-50\n    assets:bank  $-50", "    assets:cash  $-100", 1), "@ 2 EUR", "@ 2", 1)
	for _, tc := range []struct{ name, journal string }{{"EUR", input}, {"commodity-less", unitless}} {
		t.Run(tc.name, func(t *testing.T) {
			resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: tc.journal})
			opts := JournalCheckOptions{Target: target.V201}
			assert.Contains(t, codesOf(CheckJournalBalanceWithLots(resolved, decimal.Zero, opts)), CodeLotGainMismatch)
			for _, effect := range CalculatePostingEffectsFor(target.V201, resolved.Primary) {
				if effect.TransactionIndex == 1 && effect.PostingIndex == 4 {
					assert.Empty(t, effect.InferredAmounts)
				}
			}
		})
	}
}

func TestBasisFinalAverageLotsPreserveExactPooledBasis(t *testing.T) {
	opts := JournalCheckOptions{Target: target.V201}

	t.Run("complete disposal explicit zero gain", func(t *testing.T) {
		resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: `commodity A  ; lots: AVERAGE
account revenues:gain  ; type: G
2026-01-01 buy
    assets:a  3 A @@ $10
    assets:cash
2026-01-02 sell
    assets:a  -3 A @@ $10
    assets:cash  $10
    revenues:gain  $0
`})
		assert.Empty(t, CheckJournalBalanceWithLots(resolved, decimal.Zero, opts))
	})

	t.Run("complete disposal elided gain", func(t *testing.T) {
		resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: `commodity A  ; lots: AVERAGE
account revenues:gain  ; type: G
2026-01-01 buy
    assets:a  3 A @@ $10
    assets:cash
2026-01-02 sell
    assets:a  -3 A @@ $10
    assets:cash  $10
    revenues:gain
`})
		assert.Empty(t, CheckJournalBalanceWithLots(resolved, decimal.Zero, opts))
		for _, posting := range FinalizeJournalLots(resolved, opts)[1].Transaction.Postings {
			if posting.Account.GetResolvedName() == "revenues:gain" && posting.Amount != nil {
				assert.True(t, posting.Amount.Quantity.IsZero(), "unexpected phantom gain %s", posting.Amount.Quantity)
			}
		}
	})

	t.Run("multiple acquisitions keep exact pooled total", func(t *testing.T) {
		resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: `commodity A  ; lots: AVERAGE
account revenues:gain  ; type: G
2026-01-01 buy1
    assets:a  2 A @@ $10
    assets:cash
2026-01-02 buy2
    assets:a  1 A @@ $10
    assets:cash
2026-01-03 sell
    assets:a  -3 A @@ $20
    assets:cash  $20
    revenues:gain  $0
`})
		assert.Empty(t, CheckJournalBalanceWithLots(resolved, decimal.Zero, opts))
	})

	t.Run("partial depletion leaves exact residual basis", func(t *testing.T) {
		resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: `commodity A  ; lots: AVERAGE
account revenues:gain  ; type: G
2026-01-01 buy1
    assets:a  2 A @@ $10
    assets:cash
2026-01-02 buy2
    assets:a  1 A @@ $10
    assets:cash
2026-01-03 sell1
    assets:a  -1 A @@ $5
    assets:cash  $5
    revenues:gain
2026-01-04 sell2
    assets:a  -2 A @@ $15
    assets:cash  $15
    revenues:gain
`})
		assert.Empty(t, CheckJournalBalanceWithLots(resolved, decimal.Zero, opts))
		final := FinalizeJournalLots(resolved, opts)
		sum := decimal.Zero
		for _, index := range []int{2, 3} {
			for _, posting := range final[index].Transaction.Postings {
				if posting.Account.GetResolvedName() == "revenues:gain" && posting.Amount != nil {
					sum = sum.Add(posting.Amount.Quantity)
				}
			}
		}
		assert.True(t, sum.IsZero(), "disposal gains over the pooled lots sum to %s", sum)
	})
}

func TestBasisFinalExactBasisForCompleteTotalCostDisposal(t *testing.T) {
	const input = `commodity A  ; lots:
account revenues:gain  ; type: G
2026-01-01 buy
    assets:a  3 A @@ $10
    assets:cash
2026-01-02 sell
    assets:a  -3 A @@ $10
    assets:cash  $10
%s`
	opts := JournalCheckOptions{Target: target.V201}

	t.Run("explicit zero gain", func(t *testing.T) {
		resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: fmt.Sprintf(input, "    revenues:gain  $0\n")})
		assert.Empty(t, CheckJournalBalanceWithLots(resolved, decimal.Zero, opts))
	})

	t.Run("elided gain", func(t *testing.T) {
		resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: fmt.Sprintf(input, "    revenues:gain\n")})
		assert.Empty(t, CheckJournalBalanceWithLots(resolved, decimal.Zero, opts))
		postings := FinalizeJournalLots(resolved, opts)[1].Transaction.Postings
		for _, posting := range postings {
			if posting.Account.GetResolvedName() == "revenues:gain" && posting.Amount != nil {
				assert.True(t, posting.Amount.Quantity.IsZero(), "unexpected phantom gain %s", posting.Amount.Quantity)
			}
		}
	})
}

func TestBasisFinalPartialDisposalPreservesExactResidualBasis(t *testing.T) {
	const input = `commodity A  ; lots:
account revenues:gain  ; type: G
2026-01-01 buy
    assets:a  3 A @@ $10
    assets:cash
2026-01-02 sell1
    assets:a  -1 A @@ $5
    assets:cash  $5
    revenues:gain
2026-01-03 sell2
    assets:a  -2 A @@ $5
    assets:cash  $5
    revenues:gain
`
	resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: input})
	opts := JournalCheckOptions{Target: target.V201}
	assert.Empty(t, CheckJournalBalanceWithLots(resolved, decimal.Zero, opts))

	final := FinalizeJournalLots(resolved, opts)
	sum := decimal.Zero
	for _, index := range []int{1, 2} {
		for _, posting := range final[index].Transaction.Postings {
			if posting.Account.GetResolvedName() == "revenues:gain" && posting.Amount != nil {
				sum = sum.Add(posting.Amount.Quantity)
			}
		}
	}
	assert.True(t, sum.IsZero(), "disposal gains over the whole lot sum to %s", sum)
}
