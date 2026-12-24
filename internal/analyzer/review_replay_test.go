package analyzer

import (
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/include"
	"github.com/juev/hledger-lsp/internal/target"
)

func occurrenceEffect(t *testing.T, effects []PostingEffect, transaction, posting int) PostingEffect {
	t.Helper()
	for _, effect := range effects {
		if effect.TransactionIndex == transaction && effect.PostingIndex == posting {
			return effect
		}
	}
	t.Fatalf("no effect for transaction %d posting %d", transaction, posting)
	return PostingEffect{}
}

func TestReviewReplay_EffectsUseFinalizedNonConversionLotPostings(t *testing.T) {
	t.Run("subaccount cost with decimal mark", func(t *testing.T) {
		resolved := resolvedFromSourcesWithDirectives(t, target.V201, journalSource{
			path: "/main.journal",
			content: `decimal-mark .

2026-02-21
    assets:equity:{2022-02-21, INR 3,268}  2 AAA
    equity:opening-balances
`,
		})
		assert.Empty(t, CheckJournalBalanceWithLots(resolved, decimal.Zero, JournalCheckOptions{Target: target.V201}))
		effects := CalculateOccurrencePostingEffects(target.V201, resolved.Primary, resolved, 1)
		effect := occurrenceEffect(t, effects, 0, 1)
		assert.Len(t, effect.InferredAmounts, 1)
		quantity, ok := effect.InferredAmounts["INR"]
		require.True(t, ok, "inferred amounts: %#v", effect.InferredAmounts)
		assert.Equal(t, "-6536", quantity.String())
	})

	t.Run("at-cost outflow with elided receipt", func(t *testing.T) {
		resolved := resolvedFromSourcesWithDirectives(t, target.V201, journalSource{
			path: "/main.journal",
			content: `commodity FOO  ; lots: FIFO

2026-01-01 buy
    assets:cash     $-100
    assets:broker   10 FOO @ $10

2026-02-01 gift
    assets:broker   -2 FOO {$10}
    expenses:gifts
`,
		})
		assert.Empty(t, CheckJournalBalanceWithLots(resolved, decimal.Zero, JournalCheckOptions{Target: target.V201}))
		effects := CalculateOccurrencePostingEffects(target.V201, resolved.Primary, resolved, 1)
		effect := occurrenceEffect(t, effects, 1, 1)
		assert.Len(t, effect.InferredAmounts, 1)
		quantity, ok := effect.InferredAmounts["FOO"]
		require.True(t, ok, "inferred amounts: %#v", effect.InferredAmounts)
		assert.Equal(t, "2", quantity.String())
	})
}

func TestReviewReplay_AtCostSyntheticSplitKeepsAssertionAndSourceIndices(t *testing.T) {
	content := `commodity FOO  ; lots: FIFO
commodity AAPL  ; lots: FIFO
account assets:broker  ; type: A
account equity:conversion  ; type: V
account revenues:gain  ; type: G

2026-01-01 buy1
    assets:broker   5 FOO @ $10
    assets:cash     $-50

2026-01-02 buy2
    assets:broker   5 FOO @ EUR 12
    assets:cash     EUR -60

2026-01-03 buy stock
    assets:stock    10 AAPL @@ $1000
    assets:cash     $-1000

2026-02-01 mixed gift and conversion sale
    assets:broker  -6 FOO = 4 FOO
    expenses:a      5 FOO
    expenses:b      1 FOO
    assets:stock   -4 AAPL @@ $600
    equity:conversion  4 AAPL
    equity:conversion  $-400
    assets:cash     $600
    revenues:gain
`
	resolved := resolvedFromSourcesWithDirectives(t, target.V201, journalSource{path: "/main.journal", content: content})
	opts := JournalCheckOptions{Target: target.V201}
	assert.Empty(t, CheckJournalBalanceWithLots(resolved, decimal.Zero, opts))

	replays := ReplayResolvedForTarget(target.V201, resolved, []include.OccurrenceID{1})
	replay := replays[1]
	// The receipt after the split disposal keeps its source posting index.
	assert.Equal(t, "5", replay.Moved[PostingRef{TransactionIndex: 3, PostingIndex: 1}]["FOO"].String())
	// The conversion sale posting after the split keeps its source posting index.
	assert.Equal(t, "4", replay.Moved[PostingRef{TransactionIndex: 3, PostingIndex: 4}]["AAPL"].String())
	// The elided gain of the conversion sale stays at its source posting index.
	assert.Equal(t, "-200", replay.Moved[PostingRef{TransactionIndex: 3, PostingIndex: 7}]["$"].String())
}
