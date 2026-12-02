package fmtcmd

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/target"
	"github.com/juev/hledger-lsp/internal/testutil"
)

func TestOracle_FormatterSelectsTargetFromPath(t *testing.T) {
	hledger := testutil.RequireHledger(t)
	version := testutil.HledgerTarget(t, hledger)
	for _, tc := range []struct{ name, content, preserved string }{
		{"expression", "2024-01-01 оплата\n  активы:касса  100 * 2 USD\n  equity\n", "100 * 2 USD"},
		{"underscore", "2024-01-01 оплата\n  активы:касса  1_000 USD\n  equity\n", "1_000 USD"},
		{"nested years", "Y 2023\napply year 2024\napply year 2025\n1/1 inner\n  a  1 USD\n  b\nend apply year\n1/2 outer\n  a  2 USD\n  b\nend apply year\n1/3 base\n  a  3 USD\n  b\n", "end apply year"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, mode := range []string{"file", "stdin", "root"} {
				t.Run(mode, func(t *testing.T) {
					dir := t.TempDir()
					content := strings.ReplaceAll(tc.content, "\n", "\r\n")
					path := writeJournal(t, dir, "entry.journal", content)
					var args []string
					stdin, oraclePath := "", path
					switch mode {
					case "file":
						args = []string{path}
					case "stdin":
						stdin = content
					case "root":
						oraclePath = writeJournal(t, dir, "main.journal", "include entry.journal\n")
						args = []string{"--root", oraclePath, path}
					}
					before, accepted := testutil.HledgerPostingAmounts(t, hledger, oraclePath)
					require.Equal(t, version == target.V2 || tc.name == "nested years", accepted)
					code, out, stderr := run(t, stdin, args...)
					if !accepted {
						require.Equal(t, ExitError, code, stderr)
						require.Empty(t, out)
						return
					}
					require.Equal(t, ExitOK, code, stderr)
					require.Contains(t, out, tc.preserved)
					require.Contains(t, out, "\r\n")
					writeJournal(t, dir, filepath.Base(path), out)
					after, ok := testutil.HledgerPostingAmounts(t, hledger, oraclePath)
					require.True(t, ok)
					require.Equal(t, before, after)
					if mode == "stdin" {
						stdin = out
					}
					code, twice, stderr := run(t, stdin, args...)
					require.Equal(t, ExitOK, code, stderr)
					require.Equal(t, out, twice)
				})
			}
		})
	}
}

func TestFormatterFallsBackToV1WithoutHledger(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	code, _, stderr := run(t, "2024-01-01 x\n    a  1_000 USD\n    b\n")
	require.Equal(t, ExitError, code, stderr)
	require.Contains(t, stderr, "unexpected content")
}
