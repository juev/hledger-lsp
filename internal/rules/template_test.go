package rules

import (
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/target"
)

func TestDiagnostics_TemplateFunctionsAndReferences(t *testing.T) {
	input := `fields date, desc, amt, cur
amount1 %amt %cur
comment %{default(%desc, upper(%date))}
account1 assets:%(cur)
`
	rf, parseDiags := ParseForTarget(input, target.V2)
	assert.Empty(t, Diagnostics(rf, parseDiags))
}

func TestDiagnostics_TemplateFunctionErrors(t *testing.T) {
	tests := []struct {
		name  string
		input string
		code  string
		text  string
	}{
		{
			name:  "unknown function",
			input: "fields date, desc\ncomment %{uper(%desc)}\n",
			code:  "UNKNOWN_TEMPLATE_FUNCTION",
			text:  `unknown function "uper"`,
		},
		{
			name:  "wrong arity",
			input: "fields date, desc\ncomment %{upper(%date, %desc)}\n",
			code:  "TEMPLATE_FUNCTION_ARITY",
			text:  "upper takes 1 argument, but was given 2",
		},
		{
			name:  "unknown hledger field",
			input: "fields date, desc\ndescription %{desc}\n",
			code:  "UNKNOWN_HLEDGER_FIELD",
			text:  `unknown hledger field "desc". To refer to a CSV field, write %desc`,
		},
		{
			name:  "syntax error",
			input: "fields date, desc\ncomment %{lower(%desc}\n",
			code:  "TEMPLATE_SYNTAX",
			text:  "expecting ')'",
		},
		{
			name:  "field dependency loop",
			input: "fields date, desc\ncomment %{description}\nif desc\ndescription %desc %{comment}\n",
			code:  "TEMPLATE_FIELD_LOOP",
			text:  "depend on each other in a loop",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rf, parseDiags := ParseForTarget(tt.input, target.V2)
			diags := Diagnostics(rf, parseDiags)
			require.NotEmpty(t, diags)
			found := false
			for _, diag := range diags {
				if diag.Code == tt.code && strings.Contains(diag.Message, tt.text) {
					found = true
				}
			}
			assert.True(t, found, "diagnostics: %#v", diags)
		})
	}
}

func TestDiagnostics_RuleAmountExpressions(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		target  target.Target
		want    bool
		message string
	}{
		{
			name:   "hledger 2 expression and cost",
			input:  "fields date, a, b\ndecimal-mark .\namount1 10 EUR + 5 EUR @ $2\n",
			target: target.V2,
		},
		{
			name:    "different commodities",
			input:   "fields date\namount1 $1 + 1 EUR\n",
			target:  target.V2,
			want:    true,
			message: "invalid amount value",
		},
		{
			name:    "expression under hledger 1",
			input:   "fields date\namount1 $10 + $2\n",
			target:  target.V1,
			want:    true,
			message: "invalid amount value",
		},
		{
			name:   "dynamic value left to the binary",
			input:  "fields date, a, b\namount1 %a + %b\n",
			target: target.V2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rf, parseDiags := ParseForTarget(tt.input, tt.target)
			diags := Diagnostics(rf, parseDiags)
			if !tt.want {
				assert.Empty(t, diags)
				return
			}
			found := false
			for _, diag := range diags {
				if diag.Code == "INVALID_AMOUNT_VALUE" && strings.Contains(diag.Message, tt.message) {
					found = true
				}
			}
			assert.True(t, found, "diagnostics: %#v", diags)
		})
	}
}

func TestDiagnostics_RuleAmountValuesTarget1(t *testing.T) {
	rf, parseDiags := ParseForTarget("fields date\namount1 10 EUR\namount2 USD 10\n", target.V1)
	assert.Empty(t, Diagnostics(rf, parseDiags))
}

func TestDiagnostics_RuleCurrencyValues(t *testing.T) {
	dummyV2, parseDiags := ParseForTarget("fields date\ncurrency1 1.000,00 EUR\ndecimal-mark ,\n", target.V2)
	assert.Empty(t, Diagnostics(dummyV2, parseDiags))

	dummyV1, parseDiags := ParseForTarget("fields date\ncurrency1 1 USD\n", target.V1)
	assert.Contains(t, diagCodes(Diagnostics(dummyV1, parseDiags)), "INVALID_CURRENCY_VALUE")

	symbol, parseDiags := ParseForTarget("fields date\ncurrency $\n", target.V2)
	assert.Empty(t, Diagnostics(symbol, parseDiags))
}

func TestEffectiveDecimalMarkFollowsTargetOrdering(t *testing.T) {
	input := "decimal-mark .\ndecimal-mark ,\n"
	one, _ := ParseForTarget(input, target.V1)
	two, _ := ParseForTarget(input, target.V2)
	assert.Equal(t, ".", effectiveDecimalMark(one))
	assert.Equal(t, ",", effectiveDecimalMark(two))
}

func TestParse_TemplateConstructsAreLiteralInTarget1(t *testing.T) {
	rf, parseDiags := ParseForTarget("fields date, desc\ncomment %{upper(%desc)} %(desc)\n", target.V1)
	assert.Empty(t, Diagnostics(rf, parseDiags))
}

func TestParse_IfsTableAndExpressionAwareCells(t *testing.T) {
	input := `fields date, a, b
amount1 %{concat("a,b", %b)}

ifs | account2 | comment
foo | expenses:%{replace(%a, "u", "oo")} |
bar | expenses:bar | note:%{concat("a,b", "c")}
`
	rf, parseDiags := ParseForTarget(input, target.V2)
	assert.Empty(t, Diagnostics(rf, parseDiags))
	require.Len(t, rf.IfTables, 1)
	assert.Equal(t, []string{"account2", "comment"}, rf.IfTables[0].Fields)
	require.Len(t, rf.IfTables[0].Rows, 2)
	require.Len(t, rf.IfTables[0].Rows[0].Assignments, 1, "a blank ifs cell does not assign")
	assert.Equal(t, "note:%{concat(\"a,b\", \"c\")}", rf.IfTables[0].Rows[1].Assignments[1].Value)
}

func TestParse_IfsTableMergeColumn(t *testing.T) {
	input := "ifs | account2 | merge\nx | expenses:x | 1\ny | expenses:y | 0\n"
	rf, parseDiags := ParseForTarget(input, target.V2)
	require.Len(t, rf.IfTables, 1)
	require.Len(t, rf.IfBlocks, 2)
	require.Len(t, rf.IfBlocks[0].Merges, 1)
	assert.Equal(t, 1, rf.IfBlocks[0].Merges[0].Count)
	require.Len(t, rf.IfBlocks[1].Merges, 1)
	assert.Contains(t, diagCodes(Diagnostics(rf, parseDiags)), "INVALID_MERGE")
}

func TestDiagnostics_MergeLaterRowMatcher(t *testing.T) {
	input := `fields date, type, amt, cur
if %cur_2 EUR
  merge 1
  account2 assets:%cur_2
`
	rf, parseDiags := ParseForTarget(input, target.V2)
	diags := Diagnostics(rf, parseDiags)
	require.NotEmpty(t, diags)
	assert.Equal(t, "MERGE_LATER_ROW_MATCHER", diags[0].Code)
	assert.Contains(t, diags[0].Message, "matches on a later row's field (%cur_2)")
}

func TestMaxMergeCount(t *testing.T) {
	rf, _ := ParseForTarget("merge 1\nfields date, payee\n", target.V2)
	assert.Equal(t, 1, maxMergeCount(rf))
}

func TestCompleteForTarget_TemplateReferencesAndFunctions(t *testing.T) {
	tests := []struct {
		name string
		doc  string
		line int
		col  int
		want []string
	}{
		{
			name: "merged row fields",
			doc:  "merge 1\nfields date, payee\nif\n  account1 %pa",
			line: 3,
			col:  len("  account1 %pa"),
			want: []string{"%payee", "%payee_2"},
		},
		{
			name: "function names",
			doc:  "fields date, desc\ndescription %{",
			line: 1,
			col:  len("description %{"),
			want: []string{"upper", "concat", "replace"},
		},
		{
			name: "field in function argument",
			doc:  "fields date, payee\ndescription %{upper(%pa",
			line: 1,
			col:  len("description %{upper(%pa"),
			want: []string{"%payee"},
		},
		{
			name: "parenthesized field",
			doc:  "fields date, payee\naccount1 assets:%(pa",
			line: 1,
			col:  len("account1 assets:%(pa"),
			want: []string{"%(payee)"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			labels := itemLabels(CompleteForTarget(tt.doc, tt.line, tt.col, nil, nil, target.V2))
			for _, want := range tt.want {
				assert.Contains(t, labels, want)
			}
		})
	}

	labels := itemLabels(CompleteForTarget("", 0, 0, nil, nil, target.V2))
	assert.Contains(t, labels, "ifs", "hledger 2 offers the ifs table form")
	labels = itemLabels(CompleteForTarget("", 0, 0, nil, nil, target.V1))
	assert.NotContains(t, labels, "ifs")
}

func TestTemplateEditStart(t *testing.T) {
	tests := []struct {
		prefix string
		want   int
		ok     bool
	}{
		{"account1 assets:%(pa", strings.Index("account1 assets:%(pa", "%"), true},
		{"description %{upper(%pa", strings.LastIndex("description %{upper(%pa", "%"), true},
		{"description %{up", strings.Index("description %{up", "{") + 1, true},
		{"description %payee next", 0, false},
	}
	for _, tt := range tests {
		got, ok := TemplateEditStart(tt.prefix)
		assert.Equal(t, tt.ok, ok, tt.prefix)
		assert.Equal(t, tt.want, got, tt.prefix)
	}
}

func TestSemanticTokens_IfsUsesTarget2(t *testing.T) {
	tokens := SemanticTokensForTarget("ifs | account2 | comment\nfoo | expenses:x | note", target.V2)
	require.NotEmpty(t, tokens)
	assert.Equal(t, SemTokenKeyword, tokens[0].TokenType)
	assert.Equal(t, uint32(3), tokens[0].Length)
}

func TestLexer_IfsTableHeader(t *testing.T) {
	sep, start, ok := ifsTableHeader("ifs    | account2 | comment")
	assert.True(t, ok)
	assert.Equal(t, '|', sep)
	assert.Equal(t, strings.Index("ifs    | account2 | comment", "|"), start)

	_, _, ok = ifsTableHeader("ifs account2")
	assert.False(t, ok)
}

func TestParse_TemplateFieldRowSuffix(t *testing.T) {
	rf, parseDiags := ParseForTarget("fields date, amt, cur\ndescription %{concat(%amt, %amt_2)}\n", target.V2)
	assert.Empty(t, Diagnostics(rf, parseDiags))
	require.Len(t, rf.Assignments, 1)
	assert.Equal(t, "%{concat(%amt, %amt_2)}", rf.Assignments[0].Value)
}

func TestParse_IfsTableRowsKeepValueRanges(t *testing.T) {
	rf, _ := ParseForTarget("ifs | account2 | comment\nfoo | expenses:foo | note\n", target.V2)
	row := rf.IfTables[0].Rows[0]
	require.Len(t, row.Assignments, 2)
	assert.Equal(t, "expenses:foo", row.Assignments[0].Value)
	assert.NotZero(t, row.Assignments[0].ValueRange.Start.Offset)
	assert.Equal(t, "note", row.Assignments[1].Value)
}

func TestTemplateFunctions_AreStable(t *testing.T) {
	names := make([]string, len(TemplateFunctions))
	for i, function := range TemplateFunctions {
		names[i] = function.Name
	}
	assert.True(t, reflect.DeepEqual(names, []string{
		"upper", "lower", "capitalize", "capitalise", "trim", "negate", "abs",
		"concat", "default", "join", "replace", "substr",
	}))
}
