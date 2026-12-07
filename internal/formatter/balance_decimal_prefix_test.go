package formatter

import (
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/parser"
)

// BalanceDecimalPrefix is where FormatBalance's text has its decimal mark, found
// from the layout, so digits and marks in the symbol or digit group spaces in
// the number do not move it.
func TestBalanceDecimalPrefix(t *testing.T) {
	tests := []struct {
		name, directives, quantity, commodity, text string
		prefix                                      int
	}{
		{"right commodity", "", "-12.5", "USD", "-12.5 USD", 3},
		{"no mark", "", "1250", "USD", "1250 USD", 4},
		{"no commodity", "", "-3.25", "", "-3.25", 2},
		{"digit group space", "commodity 1 000.00 CHF\n", "-1250.5", "CHF", "-1 250.50 CHF", 6},
		{"decimal comma", "decimal-mark ,\ncommodity 1.000,00 EUR\n", "-12.5", "EUR", "-12,50 EUR", 3},
		{"left commodity", "commodity $1,000.00\n", "-1250", "$", "-$1,250.00", 7},
		{"quoted symbol with digits and a mark", "commodity \"A12.50\" 1,000.00\n", "-12.5", "A12.50", "-\"A12.50\" 12.50", 12},
		{"CJK symbol on the left", "commodity 円 1,000.00\n", "-1250", "円", "-円 1,250.00", 9},
		{"Cyrillic symbol on the right", "commodity 1 000,00 руб\n", "1250.5", "руб", "1 250,50 руб", 5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			journal, errs := parser.Parse(tt.directives)
			require.Empty(t, errs)
			formats := ExtractCommodityFormats(journal.Directives)
			quantity := decimal.RequireFromString(tt.quantity)

			assert.Equal(t, tt.text, FormatBalance(quantity, tt.commodity, formats))
			assert.Equal(t, tt.prefix, BalanceDecimalPrefix(quantity, tt.commodity, formats))
		})
	}
}
