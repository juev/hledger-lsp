package parser

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
