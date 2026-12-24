package parser

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/target"
)

const fixatedCostMessage = "fixated costs ({=AMT}, @ =AMT) are not supported; use an ordinary cost (@ AMT) or cost basis ({AMT}), or for a fixed value, a separate commodity with a single P price"

func TestParser_FixatedCostsRejectedOnTarget201(t *testing.T) {
	version := target.FromVersion("2.0.1")
	for _, amount := range []string{
		"1 AAPL {=$100}",
		"1 AAPL {{=$100}}",
		"1 AAPL @ =$100",
		"1 AAPL @@ =$100",
		"1 AAPL {=} @ $100",
		"1 AAPL {{=}} @ $100",
	} {
		t.Run(amount, func(t *testing.T) {
			input := "2024-01-01 x\n    a  " + amount + "\n    b\n"
			_, errs := parseForTarget(t, version, input)
			require.Len(t, errs, 1, "errors: %v", errs)

			eqOffset := strings.Index(input, "=")
			require.NotEqual(t, -1, eqOffset)
			assert.Equal(t, CodeParseUnexpected, errs[0].Code)
			assert.Equal(t, fixatedCostMessage, errs[0].Message)
			assert.Equal(t, 2, errs[0].Pos.Line)
			wantColumn := 8 + strings.Index(amount, "=")
			assert.Equal(t, wantColumn, errs[0].Pos.Column, "the diagnostic starts at the '='")
			assert.Equal(t, wantColumn+1, errs[0].End.Column)
			assert.Equal(t, eqOffset, errs[0].Pos.Offset)
			assert.Equal(t, "=", input[errs[0].Pos.Offset:errs[0].End.Offset])
		})
	}
}

func TestParser_FixatedCostsOrdinaryCostIsAcceptedOnTarget201(t *testing.T) {
	version := target.FromVersion("2.0.1")
	for _, amount := range []string{
		"1 AAPL {$100}",
		"1 AAPL {{$100}}",
		"1 AAPL @ $100",
		"1 AAPL @@ $100",
	} {
		t.Run(amount, func(t *testing.T) {
			input := "2024-01-01 x\n    a  " + amount + "\n    b\n"
			result, errs := parseForTarget(t, version, input)
			require.Empty(t, errs)
			require.Len(t, result.Journal.Transactions, 1)
			posting := result.Journal.Transactions[0].Postings[0]
			require.NotNil(t, posting.Amount)
			if posting.Cost != nil {
				assert.Equal(t, "100", posting.Cost.Amount.Quantity.String())
			} else {
				require.NotNil(t, posting.LotPrice)
				require.NotNil(t, posting.LotPrice.Cost)
				assert.Equal(t, "100", posting.LotPrice.Cost.Quantity.String())
			}
		})
	}
}

func TestParser_FixatedCostsStayAcceptedOnTarget2AndTarget1(t *testing.T) {
	for _, version := range []target.Target{target.V1, target.FromVersion("2.0")} {
		for _, amount := range []string{
			"1 AAPL {=$100}",
			"1 AAPL {{=$100}}",
			"1 AAPL {=} @ $100",
			"1 AAPL {{=}} @ $100",
		} {
			t.Run(version.String()+"/"+amount, func(t *testing.T) {
				input := "2024-01-01 x\n    a  " + amount + "\n    b\n"
				_, errs := parseForTarget(t, version, input)
				assert.Empty(t, errs)
			})
		}
	}
}

func TestParser_ContextSeparates201From20(t *testing.T) {
	assert.False(t, NewContext(target.V2).Equal(NewContext(target.V201)))
}
