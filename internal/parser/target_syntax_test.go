package parser

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/ast"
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

func TestParser_AccountAliasTagsTarget2(t *testing.T) {
	input := `account assets:bank:checking  ; alias: checking, alias: chk
2024-01-01 x
    checking:sub  1 USD
    chk
`
	result, errs := parseForTarget(t, target.V2, input)
	require.Empty(t, errs)
	require.Len(t, result.Journal.Transactions, 1)
	assert.Equal(t, "assets:bank:checking:sub", result.Journal.Transactions[0].Postings[0].Account.ResolvedName)
	assert.Equal(t, "assets:bank:checking", result.Journal.Transactions[0].Postings[1].Account.ResolvedName)
}

func TestParser_AccountAliasSubdirectiveTarget2(t *testing.T) {
	input := "account expenses:food\n    alias food\n2024-01-01 x\n    food  1 USD\n    b\n"
	result, errs := parseForTarget(t, target.V2, input)
	require.Empty(t, errs)
	assert.Equal(t, "expenses:food", result.Journal.Transactions[0].Postings[0].Account.ResolvedName)

	one, errs := parseForTarget(t, target.V1, input)
	require.Empty(t, errs)
	assert.Equal(t, "food", one.Journal.Transactions[0].Postings[0].Account.ResolvedName)
}

func TestParser_AccountAliasAppliesBeforeApplyAccountTarget2(t *testing.T) {
	input := "apply account biz\naccount assets:checking  ; alias: chk\n2024-01-01 x\n    chk  1 USD\n    equity\nend apply account\n"
	result, errs := parseForTarget(t, target.V2, input)
	require.Empty(t, errs)
	assert.Equal(t, "biz:assets:checking", result.Journal.Transactions[0].Postings[0].Account.ResolvedName)

	input = "apply account biz\nalias food = expenses:food\n2024-01-01 x\n    food  1 USD\n    equity\nend apply account\n"
	result, errs = parseForTarget(t, target.V2, input)
	require.Empty(t, errs)
	assert.Equal(t, "biz:expenses:food", result.Journal.Transactions[0].Postings[0].Account.ResolvedName)
}

func TestParser_AccountAliasEndAliasesClearsTagAliases(t *testing.T) {
	input := "account bank:checking  ; alias: b\n2024-01-01 x\n    b  1 USD\n    c\nend aliases\n2024-01-02 y\n    b  1 USD\n    c\n"
	result, errs := parseForTarget(t, target.V2, input)
	require.Empty(t, errs)
	require.Len(t, result.Journal.Transactions, 2)
	assert.Equal(t, "bank:checking", result.Journal.Transactions[0].Postings[0].Account.ResolvedName)
	assert.Equal(t, "b", result.Journal.Transactions[1].Postings[0].Account.ResolvedName)
}

func TestParser_EmptyAccountAliasTagTarget2(t *testing.T) {
	_, errs := parseForTarget(t, target.V2, "account bank:checking  ; alias:\n")
	require.NotEmpty(t, errs)
	assert.Contains(t, errs[0].Message, "alias: tag on an account directive should have an account name")
}

func TestParser_CommodityAliasTagsTarget2(t *testing.T) {
	input := `commodity USD 1.00  ; alias: $, alias: "US$"
2024-01-01 x
    a  $100
    b  -100 USD
    c  "US$" -50
`
	result, errs := parseForTarget(t, target.V2, input)
	require.Empty(t, errs)
	postings := result.Journal.Transactions[0].Postings
	require.Len(t, postings, 3)
	assert.Equal(t, "USD", postings[0].Amount.Commodity.Symbol)
	assert.Equal(t, "$", postings[0].Amount.Commodity.WrittenSymbol())
	assert.Equal(t, "USD", postings[1].Amount.Commodity.Symbol)
	assert.Equal(t, "USD", postings[2].Amount.Commodity.Symbol)

	one, errs := parseForTarget(t, target.V1, input)
	require.Empty(t, errs)
	assert.Equal(t, "$", one.Journal.Transactions[0].Postings[0].Amount.Commodity.Symbol)
}

func TestParser_CommodityAliasesMergeAcrossDeclarationsTarget2(t *testing.T) {
	input := "commodity kt  ; alias: Mt\ncommodity kt  ; alias: users\n2024-01-01 x\n    a  2 Mt\n    b  -20 users\n    c\n"
	result, errs := parseForTarget(t, target.V2, input)
	require.Empty(t, errs)
	postings := result.Journal.Transactions[0].Postings
	assert.Equal(t, "kt", postings[0].Amount.Commodity.Symbol)
	assert.Equal(t, "kt", postings[1].Amount.Commodity.Symbol)
}

func TestParser_AssertDirective(t *testing.T) {
	input := "assert none daily  type:A balance:<0  ; cash stays positive\n    skip 2026-02-03..2026-02-05  ; waiting for salary\n"
	result, errs := parseForTarget(t, target.V2, input)
	require.Empty(t, errs)
	require.Len(t, result.Journal.Directives, 1)
	assertion, ok := result.Journal.Directives[0].(ast.AssertDirective)
	require.True(t, ok)
	assert.Equal(t, "none", assertion.Kind)
	assert.Equal(t, "daily", assertion.Period)
	assert.Equal(t, "type:A balance:<0", assertion.Query)
	assert.Equal(t, "cash stays positive", assertion.Comment)
	require.Len(t, assertion.Skips, 1)
	assert.Equal(t, "2026-02-03..2026-02-05", assertion.Skips[0].Period)
	assert.Equal(t, "waiting for salary", assertion.Skips[0].Comment)
}

func TestParser_AssertSpacingAndSkips(t *testing.T) {
	tests := []struct {
		name   string
		input  string
		period string
		query  string
		skips  int
	}{
		{name: "period without query", input: "assert some monthly\n", period: "monthly"},
		{name: "quoted double space", input: "assert none  desc:'a  b'\n", query: "desc:'a  b'"},
		{name: "comments among skips", input: "assert none daily  assets\n  skip 2026-01-01\n  ; comment\n  skip 2026-01-02\n", period: "daily", query: "assets", skips: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, errs := parseForTarget(t, target.V2, tt.input)
			require.Empty(t, errs)
			assertion := result.Journal.Directives[0].(ast.AssertDirective)
			assert.Equal(t, tt.period, assertion.Period)
			assert.Equal(t, tt.query, assertion.Query)
			assert.Len(t, assertion.Skips, tt.skips)
		})
	}

	_, errs := parseForTarget(t, target.V2, "assert none daily  assets\n  skipfoo 2026-01-01\n")
	require.NotEmpty(t, errs)

	v1, errs := parseForTarget(t, target.V1, "assert none daily  assets\n")
	require.Empty(t, errs)
	assert.Empty(t, v1.Journal.Directives)
}

func TestParser_AssertKeywordLessAndErrors(t *testing.T) {
	result, errs := parseForTarget(t, target.V2, "assert some  assets\n")
	require.Empty(t, errs)
	assertion := result.Journal.Directives[0].(ast.AssertDirective)
	assert.Equal(t, "some", assertion.Kind)
	assert.Equal(t, "assets", assertion.Query)

	_, errs = parseForTarget(t, target.V2, "assert account(\"a\").total > 0\n")
	require.NotEmpty(t, errs)
	assert.Contains(t, errs[0].Message, "none or some")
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
