package parser

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/target"
)

func parseForTarget(t *testing.T, version target.Target, input string) (*ParseResult, []ParseError) {
	t.Helper()
	result, errs := ParseWithContext(strings.ReplaceAll(input, "\r\n", "\n"), NewContext(version), nil)
	return &result, errs
}

func TestParser_ApplyYearTarget2RestoresNestedBlocks(t *testing.T) {
	input := `Y 1111
apply year 2222
1/1
apply year 3333
Y 4444
2/2
end apply year
3/3
end apply year
4/4
`
	result, errs := parseForTarget(t, target.V2, input)
	require.Empty(t, errs)
	require.Len(t, result.Journal.Transactions, 4)

	assert.Equal(t, []int{2222, 4444, 2222, 1111}, []int{
		result.Journal.Transactions[0].Date.Year,
		result.Journal.Transactions[1].Date.Year,
		result.Journal.Transactions[2].Date.Year,
		result.Journal.Transactions[3].Date.Year,
	})
}

func TestParser_ApplyYearTarget1KeepsHledger1Behaviour(t *testing.T) {
	input := "Y 1111\napply year 2222\n1/1\napply year 3333\nY 4444\n2/2\nend apply year\n3/3\nend apply year\n4/4\n"
	result, errs := parseForTarget(t, target.V1, input)
	require.Empty(t, errs)
	require.Len(t, result.Journal.Transactions, 4)

	assert.Equal(t, []int{2222, 4444, 4444, 4444}, []int{
		result.Journal.Transactions[0].Date.Year,
		result.Journal.Transactions[1].Date.Year,
		result.Journal.Transactions[2].Date.Year,
		result.Journal.Transactions[3].Date.Year,
	})
}

func TestParser_ApplyYearErrors(t *testing.T) {
	t.Run("target 2 rejects an unmatched end", func(t *testing.T) {
		_, errs := parseForTarget(t, target.V2, "Y 1111\nend apply year\n")
		require.NotEmpty(t, errs)
		assert.Contains(t, errs[0].Message, "end apply year has no matching apply year")
	})

	t.Run("target 1 accepts an unmatched end", func(t *testing.T) {
		_, errs := parseForTarget(t, target.V1, "Y 1111\nend apply year\n")
		assert.Empty(t, errs)
	})

	t.Run("target 2 rejects a bare end apply", func(t *testing.T) {
		_, errs := parseForTarget(t, target.V2, "apply year 2018\nend apply\n")
		require.NotEmpty(t, errs)
		assert.Contains(t, errs[0].Message, "hledger needs the kind of apply block here")
	})

	t.Run("target 2 rejects unmatched end apply account", func(t *testing.T) {
		_, errs := parseForTarget(t, target.V2, "end apply account\n")
		require.NotEmpty(t, errs)
		assert.Contains(t, errs[0].Message, "end apply account has no matching apply account")
	})
}

func TestParser_NumberDigitGroupMarksTarget2(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"2024-01-01 x\n    a  1_000 USD\n    b\n", "1000"},
		{"2024-01-01 x\n    a  1'000 USD\n    b\n", "1000"},
		{"2024-01-01 x\r\n    a  1_000'000.50 USD\r\n    b\r\n", "1000000.5"},
		{"2024-01-01 покупка\n    расходы  1_000 USD\n    активы\r\n", "1000"},
	}
	for _, tt := range tests {
		t.Run(strings.ReplaceAll(tt.input, "\n", " "), func(t *testing.T) {
			result, errs := parseForTarget(t, target.V2, tt.input)
			require.Empty(t, errs)
			require.NotEmpty(t, result.Journal.Transactions)
			amount := result.Journal.Transactions[0].Postings[0].Amount
			require.NotNil(t, amount)
			assert.Equal(t, tt.want, amount.Quantity.String())
		})
	}
}

func TestParser_NumberDigitGroupMarksUnderTarget1AreUnexpected(t *testing.T) {
	for _, input := range []string{
		"2024-01-01 x\n    a  1_000 USD\n    b\n",
		"2024-01-01 x\n    a  1'000 USD\n    b\n",
	} {
		_, errs := parseForTarget(t, target.V1, input)
		assert.NotEmpty(t, errs, "%q", input)
	}
}

func TestParser_DecimalMarkContradictionsTarget2(t *testing.T) {
	tests := map[string]string{
		"other decimal mark": "decimal-mark ,\n2024-01-01 x\n    a  1,000.00 EUR\n    b\n",
		"repeated mark":      "decimal-mark .\n2024-01-01 x\n    a  1.2.34 EUR\n    b\n",
		"balance assertion":  "decimal-mark .\n2024-01-01 x\n    a  = 10.999.99 EUR\n    b\n",
	}
	for name, input := range tests {
		t.Run(name, func(t *testing.T) {
			_, errs := parseForTarget(t, target.V2, input)
			require.NotEmpty(t, errs)
			assert.Contains(t, errs[0].Message, "decimal mark")
		})
	}
}

func TestParser_OtherMarkRemainsDigitGroupingTarget2(t *testing.T) {
	result, errs := parseForTarget(t, target.V2, "decimal-mark ,\n2024-01-01 x\n    a  1.000.000 EUR\n    b\n")
	require.Empty(t, errs)
	amount := result.Journal.Transactions[0].Postings[0].Amount
	require.NotNil(t, amount)
	assert.Equal(t, "1000000", amount.Quantity.String())
}

func TestParser_EmptyAccountPartsTarget2(t *testing.T) {
	tests := []struct {
		name  string
		input string
		part  string
	}{
		{"posting", "2024-01-01 x\n    a::b  1\n", `a::b`},
		{"virtual posting", "2024-01-01 x\n    (a:)  1\n", `a:`},
		{"account directive", "account :a\n", `:a`},
		{"apply account", "apply account a::\n", `a::`},
		{"unicode", "2024-01-01 покупка\r\n    資産::現金  1\r\n", `資産::現金`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, errs := parseForTarget(t, target.V2, tt.input)
			require.NotEmpty(t, errs)
			assert.Contains(t, errs[0].Message, `account name "`+tt.part+`" has an empty part`)
		})
	}
}

func TestParser_EmptyAccountPartsTarget1AreAccepted(t *testing.T) {
	_, errs := parseForTarget(t, target.V1, "2024-01-01 x\n    a::b  1\n")
	assert.Empty(t, errs)
}

func TestParser_ApplyAccountAllowsOneTrailingColonTarget2(t *testing.T) {
	result, errs := parseForTarget(t, target.V2, "apply account a:\n2024-01-01 x\n    (b)  1\n")
	require.Empty(t, errs)
	require.Len(t, result.Journal.Transactions, 1)
	assert.Equal(t, "a:b", result.Journal.Transactions[0].Postings[0].Account.ResolvedName)
}

func TestParser_LotSubaccountNamesTarget2(t *testing.T) {
	valid := []string{
		"assets:stocks:{2026-01-15, $50}",
		`assets:stocks:{2026-01-15, "note", 1.5 USD}`,
		"assets:stocks:{2026-01-15, $-50}",
	}
	for _, account := range valid {
		t.Run(account, func(t *testing.T) {
			_, errs := parseForTarget(t, target.V2, "2024-01-01 x\n    "+account+"  1\n    b\n")
			assert.Empty(t, errs)
		})
	}

	tests := map[string]string{
		"invalid words": "invalid lot name: not a lot",
		"empty":         "lot subaccount name must contain a date and cost: {}",
		"date only":     "lot subaccount name must contain a date and cost: {2026-01-15}",
		"cost only":     "lot subaccount name must contain a date and cost: {$50}",
	}
	for name, want := range tests {
		t.Run(name, func(t *testing.T) {
			account := "assets:stocks:{not a lot}"
			if name != "invalid words" {
				account = map[string]string{
					"empty":     "assets:stocks:{}",
					"date only": "assets:stocks:{2026-01-15}",
					"cost only": "assets:stocks:{$50}",
				}[name]
			}
			_, errs := parseForTarget(t, target.V2, "2024-01-01 x\n    "+account+"  1\n    b\n")
			require.NotEmpty(t, errs)
			assert.Contains(t, errs[0].Message, want)
		})
	}

	_, errs := parseForTarget(t, target.V1, "2024-01-01 x\n    assets:stocks:{not a lot}  1\n    b\n")
	assert.Empty(t, errs)
}
