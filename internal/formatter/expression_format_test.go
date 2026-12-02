package formatter

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/ast"
	"github.com/juev/hledger-lsp/internal/parser"
	"github.com/juev/hledger-lsp/internal/target"
)

func mustParseTarget2(t *testing.T, content string) *ast.Journal {
	t.Helper()
	parsed, errs := parser.ParseWithContext(content, parser.NewContext(target.V2), nil)
	require.Empty(t, errs)
	return parsed.Journal
}

func TestFormatDocument_PreservesAndStabilizesAmountExpressions(t *testing.T) {
	input := strings.Join([]string{
		"2026-01-01",
		"    расходы   $100.00 + $15.00",
		"    активы:日本  $-100.00 + $-15.00",
		"",
		"2026-01-02",
		"    a   ($100.00 + $15.00) / 3",
		"    b   $47.97 * 0.05",
		"    c",
		"",
		"2026-01-03",
		"    d   10 EUR + 5 EUR @ $1.10",
		"    e   $-16.50",
		"",
		"2026-01-04",
		"    f   3 X @@ $10 + $5 (note)",
		"    g",
		"",
	}, "\n")

	options := []Options{
		{IndentSize: 4, AlignAmounts: true, AmountAlignmentMode: "right"},
		{IndentSize: 4, AlignAmounts: true, AmountAlignmentMode: "decimal"},
		{IndentSize: 4, AlignAmounts: true, AmountAlignmentMode: "decimal", AmountAlignmentTarget: AlignTargetPosting},
	}
	for _, opts := range options {
		journal := mustParseTarget2(t, input)
		once := applyEdits(input, FormatDocumentWithOptions(journal, input, nil, opts))
		assert.Contains(t, once, "$100.00 + $15.00")
		assert.Contains(t, once, "($100.00 + $15.00) / 3")
		assert.Contains(t, once, "@ $1.10")
		assert.Contains(t, once, "(note)")
		assert.Contains(t, once, "@@ $10 + $5")

		journal2 := mustParseTarget2(t, once)
		twice := applyEdits(once, FormatDocumentWithOptions(journal2, once, nil, opts))
		assert.Equal(t, once, twice, "options %#v", opts)
	}
}

func TestExpressionDecimalPrefix_HandlesLeadingAndGroupedDecimals(t *testing.T) {
	assert.Equal(t, displayWidth("($"), expressionDecimalPrefix("($.50 + $1.00)", '.'))
	assert.Equal(t, displayWidth("$1,000"), expressionDecimalPrefix("$1,000.00 + $2.00", '.'))
	assert.Equal(t, displayWidth("€1.000"), expressionDecimalPrefix("€1.000,00 + €2,00", ','))
}

func TestFormatDocument_StabilizesConsolidatedLotAnnotations(t *testing.T) {
	input := "2026-01-01 buy\n    assets:broker  10 AAPL {2026-01-15, \"lot A\", $50}\n    assets:cash  $-500\n"
	journal := mustParseTarget2(t, input)
	opts := Options{IndentSize: 4, AlignAmounts: true, AmountAlignmentMode: "decimal"}
	once := applyEdits(input, FormatDocumentWithOptions(journal, input, nil, opts))
	assert.Contains(t, once, `{2026-01-15, "lot A", $50}`)

	journal2 := mustParseTarget2(t, once)
	twice := applyEdits(once, FormatDocumentWithOptions(journal2, once, nil, opts))
	assert.Equal(t, once, twice)
}

func TestFormatDocument_StabilizesAmountExpressionsInCRLF(t *testing.T) {
	crlf := "2026-01-01\r\n    расходы   $100.00 + $15.00\r\n    активы  $-100.00 + $-15.00\r\n\r\n2026-01-02\r\n    a   ($100.00 + $15.00) / 3\r\n    b   $47.97 * 0.05\r\n    c\r\n"
	input := strings.ReplaceAll(crlf, "\r\n", "\n")
	journal := mustParseTarget2(t, input)
	opts := Options{IndentSize: 4, AlignAmounts: true, AmountAlignmentMode: "decimal"}

	once := applyEdits(input, FormatDocumentWithOptions(journal, input, nil, opts))
	journal2 := mustParseTarget2(t, once)
	twice := applyEdits(once, FormatDocumentWithOptions(journal2, once, nil, opts))
	assert.Equal(t, once, twice)
	assert.Contains(t, once, "($100.00 + $15.00) / 3")
}
