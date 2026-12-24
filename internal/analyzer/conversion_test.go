package analyzer

import (
	"fmt"
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/target"
)

func TestExplicitConversionsKeepEqualQuantitiesInDistinctCommodities(t *testing.T) {
	resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: `2000-01-01
    assets:dollar  $1 @@ €1
    equity:conversion  $-1
    equity:conversion  €1
    assets:euro  €-1
    assets:a  A1 @@ B1
    equity:conversion  A-1
    equity:conversion  B1
    assets:b  B-1
`})
	postings := resolved.Primary.Transactions[0].Postings
	require.Equal(t, []conversionMatch{{0, 1, 2}, {4, 5, 6}}, conversionMatches(target.V201, postings, nil, nil))
	assert.True(t, CheckBalanceFor(target.V201, &resolved.Primary.Transactions[0], decimal.Zero).Balanced)
}

func TestRepeatedExplicitConversionsFollowConfiguredRelease(t *testing.T) {
	resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: `2025-08-08
    expenses:taxi  THB 137.00 @@ ₹373.13
    equity:conversion:THB-₹  THB -137.00
    equity:conversion:THB-₹  ₹373.13
    assets:receivable  THB 137.00 @@ ₹373.13
    equity:conversion:THB-₹  THB -137.00
    equity:conversion:THB-₹  ₹373.13
    liabilities:card  ₹-746.26
`})
	assert.False(t, CheckBalanceFor(target.V2, &resolved.Primary.Transactions[0], decimal.Zero).Balanced)
	assert.True(t, CheckBalanceFor(target.V201, &resolved.Primary.Transactions[0], decimal.Zero).Balanced)
	assert.Empty(t, CheckJournalBalanceWithLots(resolved, decimal.Zero, JournalCheckOptions{Target: target.V201}))
}

func TestLotConversionUsesRealBasisAndAnExplicitGainAccount(t *testing.T) {
	const sale = `commodity AAPL  ; lots:
account revenues:ordinary  ; type: R
account revenues:gain  ; type: G
2026-01-02 buy
    assets:stock  10 AAPL @@ $1000
    assets:cash
2026-01-03 sell
    assets:stock  -4 AAPL @@ $600
    equity:conversion  4 AAPL
    equity:conversion  %s
    assets:cash  $600
%s`
	for _, tc := range []struct{ name, basis, gain, code string }{
		{"valid", "$-400", "    revenues:gain\n", ""},
		{"proceeds", "$-600", "", CodeLotBasisMismatch},
		{"non-gain", "$-400", "    revenues:ordinary  $-200\n", CodeLotGainMismatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: fmt.Sprintf(sale, tc.basis, tc.gain)})
			opts := JournalCheckOptions{Target: target.V201}
			diagnostics := CheckJournalBalanceWithLots(resolved, decimal.Zero, opts)
			if tc.code != "" {
				require.NotEmpty(t, diagnostics)
				assert.Equal(t, tc.code, diagnostics[0].Code)
				return
			}
			assert.Empty(t, diagnostics)
			assert.NotEmpty(t, CheckJournalBalanceWithLots(resolved, decimal.Zero, JournalCheckOptions{Target: target.V2}), "hledger 2.0 requires a selector here")
			postings := FinalizeJournalLots(resolved, opts)[1].Transaction.Postings
			require.Len(t, postings, 5)
			require.NotNil(t, postings[4].Amount)
			assert.Equal(t, "-200", postings[4].Amount.Quantity.String())
			effects := CalculatePostingEffectsFor(target.V201, resolved.Primary)
			require.NotEmpty(t, effects)
			assert.Equal(t, "-200", effects[len(effects)-1].InferredAmounts["$"].String())
			assert.Nil(t, resolved.Primary.Transactions[1].Postings[4].Amount, "do not populate the source AST")
		})
	}
}

func TestUnpricedConversionDisposalsUseBasisWithoutGain(t *testing.T) {
	const input = `commodity SA  ; lots:
commodity SB  ; lots:
2026-01-02 buy
    assets:cash  $-200
    assets:funds:sa  10 SA @@ $100
    assets:funds:sb  10 SB @@ $100
2026-01-03 fee
    expenses:fees  %s
    equity:conversion  %s
    equity:conversion  1 SA
    assets:funds:sa  -1 SA
    equity:conversion  $-10
    equity:conversion  1 SB
    assets:funds:sb  -1 SB
`
	opts := JournalCheckOptions{Target: target.V201}
	good := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: fmt.Sprintf(input, "$20", "$-10")})
	assert.Empty(t, CheckJournalBalanceWithLots(good, decimal.Zero, opts))
	postings := FinalizeJournalLots(good, opts)[1].Transaction.Postings
	require.Len(t, postings, 7)
	assert.Equal(t, "expenses:fees", postings[0].Account.GetResolvedName())
	bad := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: fmt.Sprintf(input, "$25", "$-15")})
	assert.Contains(t, codesOf(CheckJournalBalanceWithLots(bad, decimal.Zero, opts)), CodeLotBasisMismatch)
}

func TestLotConversionRetainsWrittenGainAndUsesBasis(t *testing.T) {
	resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: `commodity AAPL  ; lots:
2026-01-02 buy
    assets:stock  10 AAPL @@ $1000
    assets:cash
2026-01-03 sell
    assets:stock  -4 AAPL {2026-01-02, $100} @@ $600
    equity:conversion:$-AAPL:AAPL  4 AAPL
    equity:conversion:$-AAPL:$  $-400
    assets:cash  $600
    revenues:gain  $-200
`})
	opts := JournalCheckOptions{Target: target.V2}
	assert.Empty(t, CheckJournalBalanceWithLots(resolved, decimal.Zero, opts))
	postings := FinalizeJournalLots(resolved, opts)[1].Transaction.Postings
	require.Len(t, postings, 5)
	require.NotNil(t, postings[4].Amount)
	assert.Equal(t, "revenues:gain", postings[4].Account.GetResolvedName())
	assert.Equal(t, "-200", postings[4].Amount.Quantity.String())
}

func TestDeclaredConversionAccountUsedAcrossInclude(t *testing.T) {
	resolved := resolvedFromSourcesV2(t,
		journalSource{path: "/main.journal", content: "account trades  ; type: V\ninclude trades.journal\n"},
		journalSource{path: "/trades.journal", content: `2026-01-01 conversion
    expenses:taxi  1 A @@ $2
    trades:a  -1 A
    trades:b  $2
    assets:cash  $-2
`},
	)
	assert.Empty(t, CheckJournalBalanceWithLots(resolved, decimal.Zero, JournalCheckOptions{Target: target.V2}))
}

func TestExplicitConversionUsesNativeAmountsForBalanceAndInference(t *testing.T) {
	const prefix = `2026-01-01 conversion
    expenses:taxi      1 A @@ $2
    equity:conversion  -1 A
    equity:conversion  $2
`
	const account = "    assets:cash"
	resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: prefix + account + "  $-2\n"})
	assert.True(t, CheckBalanceFor(target.V2, &resolved.Primary.Transactions[0], decimal.Zero).Balanced)
	assert.Empty(t, CheckJournalBalanceWithLots(resolved, decimal.Zero, JournalCheckOptions{Target: target.V2}))

	resolved = resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: prefix + account + "\n"})
	effects := CalculatePostingEffectsFor(target.V2, resolved.Primary)
	require.Len(t, effects, 4)
	amounts := effects[3].InferredAmounts
	assert.Len(t, amounts, 1)
	assert.Equal(t, "-2", amounts["$"].String())
}
