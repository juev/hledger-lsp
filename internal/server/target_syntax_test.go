package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.lsp.dev/uri"

	"github.com/juev/hledger-lsp/internal/target"
)

const fixatedCostMessage = "fixated costs ({=AMT}, @ =AMT) are not supported; use an ordinary cost (@ AMT) or cost basis ({AMT}), or for a fixed value, a separate commodity with a single P price"

func hledgerVersionBinary(t *testing.T, version string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hledger")
	script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo 'hledger " + version + ", linux-x86_64'; exit 0; fi\nexit 1\n"
	require.NoError(t, os.WriteFile(path, []byte(script), 0o700))
	return path
}

func TestServerPublishesHledger2AssertDirectiveFailure(t *testing.T) {
	content := "2026-01-01\n    assets:cash  10\n    equity\nassert none  assets:cash\n"
	dir := t.TempDir()
	mainPath := writeWorkspaceFile(t, dir, "main.journal", content)
	ts := startWorkspace(t, dir, hledgerVersionBinary(t, "2.0"))
	ts.settingsMu.RLock()
	generation := ts.settingsGeneration
	ts.settingsMu.RUnlock()
	ts.applyResolvedTarget(generation, target.V2)
	require.NoError(t, os.WriteFile(mainPath, []byte(content), 0o600))
	require.Equal(t, target.V2, ts.getSettings().Target)
	resolved, errs := ts.loader.Load(mainPath)
	require.Empty(t, errs)
	diags := ts.journalDiagnostics(resolved, false)
	found := false
	for _, diag := range diags {
		if diag.Code == "ASSERT_DIRECTIVE_FAILED" {
			found = true
		}
	}
	assert.True(t, found, "diagnostics: %#v", diags)
}

func TestServerTargetGatesHledger2Syntax(t *testing.T) {
	tests := []struct {
		name     string
		content  string
		code     string
		codeOnV2 bool
	}{
		{
			name:    "digit group underscore",
			content: "2024-01-01 x\n    a  1_000 USD\n    b\n",
			code:    "PARSE_UNEXPECTED",
		},
		{
			name:    "empty posting date",
			content: "2024-01-01 x\n    a  1 USD  ; date:\n    b\n",
			code:    "EMPTY_DATE_TAG",
		},
		{
			name:    "amount expression",
			content: "2024-01-01 x\n    a  $10 + $2\n    b\n",
			code:    "PARSE_UNEXPECTED",
		},
		{
			name:     "empty account part",
			content:  "2024-01-01 x\n    a::b  1 USD\n    c\n",
			code:     "INVALID_ACCOUNT",
			codeOnV2: true,
		},
		{
			name:     "invalid lot subaccount",
			content:  "2024-01-01 x\n    assets:stocks:{not a lot}  1 USD\n    b\n",
			code:     "INVALID_ACCOUNT",
			codeOnV2: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			mainPath := writeWorkspaceFile(t, dir, "main.journal", tt.content)

			assertTarget := func(version string, wantCode bool) {
				t.Helper()
				ts := startWorkspace(t, dir, hledgerVersionBinary(t, version))
				wantTarget := target.FromVersion(version)
				require.Equal(t, wantTarget, ts.getSettings().Target)
				require.Equal(t, wantTarget, ts.loader.Target())
				mainURI := uri.File(mainPath)
				require.NoError(t, ts.openDocument(mainURI, tt.content))
				ts.eventuallyDiagnostics(t, mainURI, func(codes []string) bool {
					hasCode := containsPrefix(codes, tt.code+":")
					if wantCode {
						return hasCode
					}
					return !hasCode
				})
				codes, _ := ts.lastDiagnosticsFor(mainURI)
				hasCode := containsPrefix(codes, tt.code+":")
				assert.Equal(t, wantCode, hasCode, "diagnostics: %s", strings.Join(codes, "\n"))
			}

			assertTarget("1.52.4", !tt.codeOnV2)
			assertTarget("2.0", tt.codeOnV2)
			assertTarget("2.0.1", tt.codeOnV2)
		})
	}
}

func TestServerTarget201DiagnosesFixatedCosts(t *testing.T) {
	content := "2024-01-01 buy\n    assets:stocks  1 AAPL {=$100}\n    assets:cash\n"
	for _, tc := range []struct {
		version string
		want    bool
	}{
		{version: "2.0"},
		{version: "2.0.1", want: true},
	} {
		t.Run(tc.version, func(t *testing.T) {
			dir := t.TempDir()
			mainPath := writeWorkspaceFile(t, dir, "main.journal", content)
			ts := startWorkspace(t, dir, hledgerVersionBinary(t, tc.version))

			diagnostics, err := ts.openAndWait(uri.File(mainPath), content)

			require.NoError(t, err)
			codes := strings.Join(diagnosticCodes(diagnostics), "\n")
			if tc.want {
				assert.Contains(t, codes, "PARSE_UNEXPECTED: "+fixatedCostMessage)
			} else {
				assert.NotContains(t, codes, "fixated costs")
			}
		})
	}
}

func TestServerTarget2RejectsBareEndApply(t *testing.T) {
	content := "apply year 2018\nend apply\n"
	dir := t.TempDir()
	mainPath := writeWorkspaceFile(t, dir, "main.journal", content)
	ts := startWorkspace(t, dir, hledgerVersionBinary(t, "2.0"))

	diagnostics, err := ts.openAndWait(uri.File(mainPath), content)

	require.NoError(t, err)
	assert.Contains(t, strings.Join(diagnosticCodes(diagnostics), "\n"), "hledger needs the kind of apply block here")
}

func TestServerTarget1KeepsApplyYearBehaviour(t *testing.T) {
	content := "Y 1111\napply year 2222\n1/1\nend apply year\n2/2\n"
	dir := t.TempDir()
	mainPath := writeWorkspaceFile(t, dir, "main.journal", content)
	ts := startWorkspace(t, dir, hledgerVersionBinary(t, "1.52.4"))

	diagnostics, err := ts.openAndWait(uri.File(mainPath), content)

	require.NoError(t, err)
	assert.Empty(t, diagnosticCodes(diagnostics))
	journal, _ := ts.cachedJournal(uri.File(mainPath), content)
	require.Len(t, journal.Transactions, 2)
	assert.Equal(t, 2222, journal.Transactions[0].Date.Year)
	assert.Equal(t, 2222, journal.Transactions[1].Date.Year)
}

func TestServerTarget2RestoresApplyYear(t *testing.T) {
	content := "Y 1111\napply year 2222\n1/1\nend apply year\n2/2\n"
	dir := t.TempDir()
	mainPath := writeWorkspaceFile(t, dir, "main.journal", content)
	ts := startWorkspace(t, dir, hledgerVersionBinary(t, "2.0"))

	diagnostics, err := ts.openAndWait(uri.File(mainPath), content)

	require.NoError(t, err)
	assert.Empty(t, diagnosticCodes(diagnostics))
	journal, _ := ts.cachedJournal(uri.File(mainPath), content)
	require.Len(t, journal.Transactions, 2)
	assert.Equal(t, 2222, journal.Transactions[0].Date.Year)
	assert.Equal(t, 1111, journal.Transactions[1].Date.Year)
}
