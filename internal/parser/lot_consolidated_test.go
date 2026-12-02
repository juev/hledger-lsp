package parser

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/ast"
	"github.com/juev/hledger-lsp/internal/formatter"
	"github.com/juev/hledger-lsp/internal/target"
)

func TestParser_ConsolidatedLotAnnotationTarget2(t *testing.T) {
	input := "2026-01-01 buy\n    assets:broker   10 AAPL {2026-01-15, \"lot A\", $50}\n    assets:cash    $-500\n"
	result, errs := parseForTarget(t, target.V2, input)
	require.Empty(t, errs)
	lot := result.Journal.Transactions[0].Postings[0].LotPrice
	require.NotNil(t, lot)
	assert.True(t, lot.Consolidated)
	assert.Equal(t, "2026-01-15", lot.Date)
	assert.Equal(t, "lot A", lot.Label)
	require.NotNil(t, lot.Cost)
	assert.Equal(t, "$50", formatter.FormatAmount(lot.Cost, nil))

	formatted := formatter.FormatPosting(&result.Journal.Transactions[0].Postings[0], 4)
	assert.Contains(t, formatted, `{2026-01-15, "lot A", $50}`)
}

func TestParser_ConsolidatedLotAnnotationWithQuotedCommodity(t *testing.T) {
	input := "decimal-mark ,\n\n2026-01-01 buy\n    assets:broker   10 AAPL {2026-01-15, \"a, b\", \"an, odd, commodity\" 1,5}\n    assets:cash\n"
	result, errs := parseForTarget(t, target.V2, input)
	require.Empty(t, errs)
	lot := result.Journal.Transactions[0].Postings[0].LotPrice
	require.NotNil(t, lot)
	assert.Equal(t, "a, b", lot.Label)
	require.NotNil(t, lot.Cost)
	assert.Equal(t, "1.5", lot.Cost.Quantity.String())
	assert.Equal(t, "an, odd, commodity", lot.Cost.Commodity.Symbol)
}

func TestParser_ConsolidatedLotAnnotationRejectsOutOfOrderParts(t *testing.T) {
	_, errs := parseForTarget(t, target.V2, "2026-01-01 buy\n    assets:broker   10 AAPL {$50, \"lot A\"}\n    assets:cash\n")
	assert.NotEmpty(t, errs)
}

func TestParser_LotAnnotationTarget1RemainsLedgerStyle(t *testing.T) {
	result, errs := parseForTarget(t, target.V1, "2026-01-01 buy\n    assets:broker   10 AAPL {$50} [2026-01-15] (lot A)\n    assets:cash\n")
	require.Empty(t, errs)
	lot := result.Journal.Transactions[0].Postings[0].LotPrice
	require.NotNil(t, lot)
	assert.False(t, lot.Consolidated)
	assert.Equal(t, "2026-01-15", lot.Date)
	assert.Equal(t, "lot A", lot.Label)
}

func TestParser_CommodityDirectiveKeepsTags(t *testing.T) {
	result, errs := parseForTarget(t, target.V2, "commodity 1.00 AAPL  ; lots:\n")
	require.Empty(t, errs)
	directive, ok := result.Journal.Directives[0].(ast.CommodityDirective)
	require.True(t, ok)
	require.Len(t, directive.Tags, 1)
	assert.Equal(t, "lots", directive.Tags[0].Name)
	assert.Equal(t, "", directive.Tags[0].Value)
}
