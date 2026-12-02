package rules

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/cli"
	"github.com/juev/hledger-lsp/internal/target"
	"github.com/juev/hledger-lsp/internal/testutil"
)

func TestOracle_TemplateRulesMatchHledger(t *testing.T) {
	path := testutil.RequireHledger(t)
	if target.FromVersion(cli.NewClient(path, 10*time.Second).Version()) != target.V2 {
		t.Skip("hledger 2 is required for advanced rules")
	}

	dir := t.TempDir()
	data := filepath.Join(dir, "data.csv")
	rulesFile := filepath.Join(dir, "data.rules")
	rulesText := `fields date, desc, cat, amt, cur
description %{default(%cat, upper(%desc))}
account1 assets:%(cur)
account2 expenses:%{lower(%cat)}
amount1 %{negate(%amt)} %{upper(%cur)}
`
	require.NoError(t, os.WriteFile(data, []byte("2026-01-05,  AMAZON mktp  ,Shopping,(12.50),usd,\n"), 0o600))
	require.NoError(t, os.WriteFile(rulesFile, []byte(rulesText), 0o600))

	cmd := exec.Command(path, "-f", data, "--rules", rulesFile, "print")
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "hledger output:\n%s", output)
	assert.Contains(t, string(output), "expenses:shopping")
	assert.Contains(t, string(output), "12.50 USD")

	rf, parseDiags := ParseForTarget(rulesText, target.V2)
	assert.Empty(t, Diagnostics(rf, parseDiags))
}

func TestOracle_TemplateRuleErrorsMatchHledger(t *testing.T) {
	path := testutil.RequireHledger(t)
	if target.FromVersion(cli.NewClient(path, 10*time.Second).Version()) != target.V2 {
		t.Skip("hledger 2 is required for advanced rules")
	}

	dir := t.TempDir()
	data := filepath.Join(dir, "data.csv")
	rulesFile := filepath.Join(dir, "data.rules")
	rulesText := "fields date, desc\ncomment %{uper(%desc)}\n"
	require.NoError(t, os.WriteFile(data, []byte("2026-01-05,fuel\n"), 0o600))
	require.NoError(t, os.WriteFile(rulesFile, []byte(rulesText), 0o600))

	cmd := exec.Command(path, "-f", data, "--rules", rulesFile, "print")
	output, err := cmd.CombinedOutput()
	require.Error(t, err)
	assert.Contains(t, string(output), "unknown function")

	rf, parseDiags := ParseForTarget(rulesText, target.V2)
	assert.Contains(t, diagCodes(Diagnostics(rf, parseDiags)), "UNKNOWN_TEMPLATE_FUNCTION")
}
