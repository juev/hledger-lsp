package parser

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/ast"
	"github.com/juev/hledger-lsp/internal/formatter"
	"github.com/juev/hledger-lsp/internal/target"
)

func TestParser_AmountExpressionsTarget2(t *testing.T) {
	tests := []struct {
		name   string
		input  string
		want   []string
		errors bool
	}{
		{
			name:  "addition",
			input: "2024-01-01 x\n    a  $10.00 + $2.50\n    b\n",
			want:  []string{"12.5"},
		},
		{
			name:  "parentheses division rounds by entry precision",
			input: "2024-01-01 x\n    a  ($100.00 + $15.00) / 3\n    b  $47.97 * 0.05\n    c\n",
			want:  []string{"38.33", "2.4"},
		},
		{
			name:  "number divided by commodity amount",
			input: "2024-01-01 x\n    a  9/$3\n    b  -3 USD\n",
			want:  []string{"3", "-3"},
		},
		{
			name:  "cost expression",
			input: "2024-01-01 x\n    a  1 GBP @ (1/1.14 EUR)\n    b\n",
			want:  []string{"1"},
		},
		{
			name:   "different commodities rejected",
			input:  "2024-01-01 x\n    a  $1 + 1 EUR\n    b\n",
			errors: true,
		},
		{
			name:   "multiplying two commodity amounts rejected",
			input:  "2024-01-01 x\n    a  $2 * $1\n    b\n",
			errors: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, errs := parseForTarget(t, target.V2, tt.input)
			if tt.errors {
				assert.NotEmpty(t, errs)
				return
			}
			require.Empty(t, errs)
			require.NotEmpty(t, result.Journal.Transactions)
			postings := result.Journal.Transactions[0].Postings
			for i, want := range tt.want {
				require.Less(t, i, len(postings))
				require.NotNil(t, postings[i].Amount)
				assert.Equal(t, want, postings[i].Amount.Quantity.String(), "posting %d", i)
			}
		})
	}
}

func TestParser_AmountExpressionsTarget1Reject(t *testing.T) {
	_, errs := parseForTarget(t, target.V1, "2024-01-01 x\n    a  $10 + $2\n    b\n")
	assert.NotEmpty(t, errs)
}

func TestParser_AmountExpressionKeepsSourceAndCost(t *testing.T) {
	result, errs := parseForTarget(t, target.V2, "2024-01-01 x\n    a  10 EUR + 5 EUR @ $1.10\n    b\n")
	require.Empty(t, errs)
	amount := result.Journal.Transactions[0].Postings[0].Amount
	require.NotNil(t, amount)
	assert.Equal(t, "15", amount.Quantity.String())
	assert.Equal(t, "10 EUR + 5 EUR", amount.RawExpression)
	assert.Equal(t, "10 EUR + 5 EUR", formatter.FormatAmount(amount, nil))

	cost := result.Journal.Transactions[0].Postings[0].Cost
	require.NotNil(t, cost)
	assert.Equal(t, "$1.10", formatter.FormatAmount(&cost.Amount, nil))
}

func TestParser_AmountExpressionAppliesDefaultCommodityToTheResult(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "division uses the default precision",
			input: "D $1,000.00\n\n2026-01-01 x\n    a  5 / 2\n    b\n",
			want:  "2.5",
		},
		{
			name:  "a bare operand takes an explicit commodity",
			input: "D $1,000.00\n\n2026-01-01 x\n    a  10 EUR + 2\n    b\n",
			want:  "12",
		},
		{
			name:  "an explicit result keeps its own commodity",
			input: "D $1,000.00\n\n2026-01-01 x\n    a  $10 * 0.15\n    b\n",
			want:  "2",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, errs := parseForTarget(t, target.V2, tt.input)
			require.Empty(t, errs)
			amount := result.Journal.Transactions[0].Postings[0].Amount
			require.NotNil(t, amount)
			assert.Equal(t, tt.want, amount.Quantity.String())
		})
	}
}

func TestParser_AmountExpressionRoundsPeriodicAndAutoPostingsSeparately(t *testing.T) {
	result, errs := parseForTarget(t, target.V2, "~ monthly from 2026-01 to 2026-02\n    a  $100/3\n    b  $100.00/3\n    c\n\n= x\n    (y)  $10/3\n")
	require.Empty(t, errs)
	require.Len(t, result.Journal.PeriodicTransactions, 1)
	periodic := result.Journal.PeriodicTransactions[0].Postings
	require.Len(t, periodic, 3)
	assert.Equal(t, "33", periodic[0].Amount.Quantity.String())
	assert.Equal(t, "33.33", periodic[1].Amount.Quantity.String())

	require.Len(t, result.Journal.AutoPostingRules, 1)
	auto := result.Journal.AutoPostingRules[0].Postings
	require.Len(t, auto, 1)
	assert.Equal(t, "3", auto[0].Amount.Quantity.String())
}

func TestParser_AmountExpressionUsesAnAssertionOnlyPostingPrecision(t *testing.T) {
	result, errs := parseForTarget(t, target.V2, "2026-01-01\n    a  $10/3\n    b  = $-3.33\n")
	require.Empty(t, errs)
	postings := result.Journal.Transactions[0].Postings
	require.Len(t, postings, 2)
	require.NotNil(t, postings[0].Amount)
	assert.Equal(t, "3.33", postings[0].Amount.Quantity.String())
}

func TestParser_AmountExpressionIgnoresExplicitAssertionAndCostPrecision(t *testing.T) {
	result, errs := parseForTarget(t, target.V2, "2026-01-01\n    a  $100/3  = $33.33\n    b\n\n2026-01-02\n    c  $10/3 @ $1.2345\n    d\n")
	require.Empty(t, errs)
	first := result.Journal.Transactions[0].Postings[0].Amount
	second := result.Journal.Transactions[1].Postings[0].Amount
	require.NotNil(t, first)
	require.NotNil(t, second)
	assert.Equal(t, "33", first.Quantity.String())
	assert.Equal(t, "3", second.Quantity.String())
}

func TestParser_AmountExpressionCostDivisionKeepsExactResult(t *testing.T) {
	result, errs := parseForTarget(t, target.V2, "2026-01-01\n    a  1 GBP @ $10/4\n    b\n\n2026-01-02\n    c  1 GBP @ $10/1.14\n    d\n\n2026-01-03\n    e  1 GBP @ $1.0000000000/3\n    f\n")
	require.Empty(t, errs)
	costs := make([]*ast.Amount, 0, 3)
	for _, tx := range result.Journal.Transactions {
		require.NotEmpty(t, tx.Postings)
		require.NotNil(t, tx.Postings[0].Cost)
		costs = append(costs, &tx.Postings[0].Cost.Amount)
	}
	assert.Equal(t, "2.5", costs[0].Quantity.String())
	assert.Equal(t, int32(-255), costs[1].Quantity.Exponent())
	assert.Equal(t, int32(-255), costs[2].Quantity.Exponent())
}

func TestParser_AmountExpressionRejectsAnAutoPostingMultiplier(t *testing.T) {
	_, errs := parseForTarget(t, target.V2, "= x\n    (y)  *($1 + $2)\n\n2026-01-15\n    x  $1.00\n    z\n")
	assert.NotEmpty(t, errs)
}

func TestParser_AmountExpressionReportsSemanticErrors(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "addition of different commodities",
			input: "2026-01-01\n    a  $1 + 1 EUR\n    b\n",
			want:  "can't add amounts with different commodities ($ and EUR)",
		},
		{
			name:  "subtraction of different commodities",
			input: "2026-01-01\n    a  $1 - 1 EUR\n    b\n",
			want:  "can't subtract amounts with different commodities ($ and EUR)",
		},
		{
			name:  "division of two commodity amounts",
			input: "2026-01-01\n    a  $9 / $3\n    b\n",
			want:  "can't divide two amounts with commodity symbols",
		},
		{
			name:  "division by zero",
			input: "2026-01-01\n    a  $1 / 0\n    b\n",
			want:  "division by zero",
		},
		{
			name:  "error in a cost expression",
			input: "2026-01-01\n    a  1 GBP @ $1 + 1 EUR\n    b\n",
			want:  "can't add amounts with different commodities ($ and EUR)",
		},
		{
			name:  "slash read as part of a commodity",
			input: "2026-01-01\n    a  10 EUR/4\n    b\n",
			want:  "this / is read as part of the commodity symbol EUR/; to divide, write a space before it",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, errs := parseForTarget(t, target.V2, tt.input)
			require.NotEmpty(t, errs)
			assert.Contains(t, errs[0].Message, tt.want)
		})
	}
}

func TestParser_AmountExpressionDoesNotReadCommentsAsDivisionTypos(t *testing.T) {
	result, errs := parseForTarget(t, target.V2, "2026-01-01\n    a  10 EUR / 4  ; see docs/4\n    b\n")
	require.Empty(t, errs)
	amount := result.Journal.Transactions[0].Postings[0].Amount
	require.NotNil(t, amount)
	assert.Equal(t, "2", amount.Quantity.String())
}

func TestParser_ParenthesizedAmountExpression(t *testing.T) {
	result, errs := parseForTarget(t, target.V2, "2026-01-01\n    a  ($1)\n    b\n")
	require.Empty(t, errs)
	amount := result.Journal.Transactions[0].Postings[0].Amount
	require.NotNil(t, amount)
	assert.Equal(t, "1", amount.Quantity.String())
	assert.Equal(t, "($1)", amount.RawExpression)
}

func TestParser_AmountExpressionKeepsNonASCII(t *testing.T) {
	result, errs := parseForTarget(t, target.V2, "2026-01-01\n    расходы:日本  10 EUR + 5 EUR\n    активы\n")
	require.Empty(t, errs)
	posting := result.Journal.Transactions[0].Postings[0]
	require.NotNil(t, posting.Amount)
	assert.Equal(t, "15", posting.Amount.Quantity.String())
	assert.Equal(t, "10 EUR + 5 EUR", posting.Amount.RawExpression)
}
