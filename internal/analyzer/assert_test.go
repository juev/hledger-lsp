package analyzer

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/target"
)

func checkAsserts(t *testing.T, content string) []SourcedDiagnostic {
	t.Helper()
	resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: content})
	return CheckJournalAsserts(resolved, JournalCheckOptions{Target: target.V2})
}

func TestAsserts_SomeAndNone(t *testing.T) {
	assert.Empty(t, checkAsserts(t, `2026-01-01 opening
    assets:cash   10
    equity
assert some  desc:'opening'
assert none  assets:oldbank
`))

	diagnostics := checkAsserts(t, `2026-01-01
    assets:cash   10
    equity
assert some  desc:'missing'
`)
	require.Len(t, diagnostics, 1)
	assert.Equal(t, CodeAssertDirectiveFailed, diagnostics[0].Code)
}

func TestAsserts_DailyBalanceDetectsATemporaryDip(t *testing.T) {
	diagnostics := checkAsserts(t, `2026-01-01
    assets:checking  100
    equity
2026-02-03
    expenses:rent  110
    assets:checking
2026-02-05
    assets:checking  1000
    income:salary
assert none daily  type:A balance:<0
`)
	require.Len(t, diagnostics, 1)
	assert.Contains(t, diagnostics[0].Message, "2026-02-03")
}

func TestAsserts_ChangeAndDepth(t *testing.T) {
	assert.Empty(t, checkAsserts(t, `2026-01-01
    expenses:dining:restaurant  300
    expenses:dining:cafe        300
    assets:cash
assert none monthly  expenses:dining change:>+500
`))

	diagnostics := checkAsserts(t, `2026-01-01
    expenses:dining:restaurant  300
    expenses:dining:cafe        300
    assets:cash
assert none monthly  expenses:dining depth:2 change:>+500
`)
	require.Len(t, diagnostics, 1)
}

func TestAsserts_SkipPeriodsAndComments(t *testing.T) {
	assert.Empty(t, checkAsserts(t, `2026-01-01
    assets:checking  100
    equity
2026-02-03
    expenses:rent  110
    assets:checking
2026-02-05
    assets:checking  1000
    income:salary
assert none daily  type:A balance:<0
  skip 2026-02-03..2026-02-05  ; waiting for salary
`))
}

func TestAsserts_SkipErrors(t *testing.T) {
	tests := []struct {
		name  string
		input string
		text  string
	}{
		{
			name: "skip needs an interval",
			input: `2026-01-01
    assets:cash  10
    equity
assert none  assets:cash
  skip 2026-02
`,
			text: "skip is only allowed",
		},
		{
			name: "skip cannot contain an interval",
			input: `2026-01-01
    assets:cash  10
    equity
assert none daily  assets:cash
  skip monthly in 2026
`,
			text: "can't have a report interval",
		},
		{
			name: "unparseable skip",
			input: `2026-01-01
    assets:cash  10
    equity
assert none daily  assets:cash
  skip blah
`,
			text: "could not parse this as a period",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			diagnostics := checkAsserts(t, tt.input)
			require.Len(t, diagnostics, 1)
			assert.Contains(t, diagnostics[0].Message, tt.text)
		})
	}
}

func TestAsserts_ChangeWithEmptyPeriod(t *testing.T) {
	diagnostics := checkAsserts(t, `2026-01-05
    assets:checking  1000
    income:salary
2026-03-05
    assets:checking  1000
    income:salary
assert some monthly  income:salary
`)
	require.Len(t, diagnostics, 1)
	assert.Contains(t, diagnostics[0].Message, "2026-02")
}

func TestAsserts_DateQueryLimitsCheckpoints(t *testing.T) {
	diagnostics := checkAsserts(t, `2026-01-01
    assets:cash  10
    equity
assert none  assets:cash date:2027-
`)
	assert.Empty(t, diagnostics)
}

func TestAsserts_FirstFailingDirectiveStops(t *testing.T) {
	diagnostics := checkAsserts(t, `2026-01-01
    assets:cash  10
    equity
assert none  assets:cash
assert none  assets:cash
`)
	require.Len(t, diagnostics, 1)
}

func TestAsserts_IncludeTree(t *testing.T) {
	resolved := resolvedFromSourcesV2(t,
		journalSource{path: "/main.journal", content: "include child.journal\n"},
		journalSource{path: "/child.journal", content: `2026-01-01
    assets:cash  10
    equity
assert some  assets:cash
`})
	assert.Empty(t, CheckJournalAsserts(resolved, JournalCheckOptions{Target: target.V2}))
}

func TestAsserts_Target1Ignored(t *testing.T) {
	resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: `2026-01-01
    assets:cash  10
    equity
assert none  assets:cash
`})
	// A target 1 context drops the directive at parse time; asserting here with
	// the V1 target must therefore stay silent.
	resolved.Primary = resolved.Occurrences[0].Journal
	assert.Empty(t, CheckJournalAsserts(resolved, JournalCheckOptions{Target: target.V1}))
}
