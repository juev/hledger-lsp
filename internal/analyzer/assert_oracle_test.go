package analyzer

import (
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/cli"
	"github.com/juev/hledger-lsp/internal/target"
	"github.com/juev/hledger-lsp/internal/testutil"
)

func TestOracle_AssertDirectivesMatchHledger(t *testing.T) {
	path := testutil.RequireHledger(t)
	if target.FromVersion(cli.NewClient(path, 10*time.Second).Version()) != target.V2 {
		t.Skip("hledger 2 is required for assert directives")
	}
	tests := []struct {
		name  string
		input string
		valid bool
	}{
		{
			name: "none and some pass",
			input: `2026-01-01 opening
    assets:cash  10
    equity
assert some  desc:'opening'
assert none  assets:oldbank
`,
			valid: true,
		},
		{
			name: "some fails when nothing matches",
			input: `2026-01-01
    assets:cash  10
    equity
assert some  desc:'missing'
`,
		},
		{
			name: "daily balance catches a dip",
			input: `2026-01-01
    assets:checking  100
    equity
2026-02-03
    expenses:rent  110
    assets:checking
2026-02-05
    assets:checking  1000
    income:salary
assert none daily  type:A balance:<0
`,
		},
		{
			name: "skip covers the dip",
			input: `2026-01-01
    assets:checking  100
    equity
2026-02-03
    expenses:rent  110
    assets:checking
2026-02-05
    assets:checking  1000
    income:salary
assert none daily  type:A balance:<0
  skip 2026-02-03..2026-02-05
`,
			valid: true,
		},
		{
			name: "change requires postings in every month",
			input: `2026-01-05
    assets:checking  1000
    income:salary
2026-03-05
    assets:checking  1000
    income:salary
assert some monthly  income:salary
`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := exec.Command(path, "-f", "-", "check")
			cmd.Stdin = strings.NewReader(tt.input)
			accepted := cmd.Run() == nil
			require.Equal(t, tt.valid, accepted, "hledger acceptance of:\n%s", tt.input)

			resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: tt.input})
			diagnostics := CheckJournalAsserts(resolved, JournalCheckOptions{Target: target.V2})
			assert.Equal(t, tt.valid, len(diagnostics) == 0, "diagnostics: %#v", diagnostics)
		})
	}
}
