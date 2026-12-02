package parser

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/target"
)

func TestValidateAmount(t *testing.T) {
	tests := []struct {
		name        string
		value       string
		target      target.Target
		decimalMark string
		valid       bool
	}{
		{name: "plain amount", value: "$12.50", target: target.V2, valid: true},
		{name: "word commodity after number", value: "10 EUR", target: target.V1, valid: true},
		{name: "word commodity before number", value: "USD 10", target: target.V1, valid: true},
		{name: "grouped amount with word commodity", value: "1,000.00 EUR", target: target.V1, valid: true},
		{name: "expression and cost", value: "10 EUR + 5 EUR @ $2", target: target.V2, valid: true},
		{name: "different commodities", value: "$1 + 1 EUR", target: target.V2, valid: false},
		{name: "expression under hledger 1", value: "$10 + $2", target: target.V1, valid: false},
		{name: "dummy currency with decimal comma", value: "1.000,00 EUR", target: target.V2, decimalMark: ",", valid: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateAmount(tt.value, AmountValidation{Target: tt.target, DecimalMark: tt.decimalMark})
			assert.Equal(t, tt.valid, err == nil, "error: %v", err)
		})
	}
}

func TestValidateAmount_RejectsTrailingContent(t *testing.T) {
	err := ValidateAmount("$1 unexpected", AmountValidation{Target: target.V2})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unexpected content")
}
