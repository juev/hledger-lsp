package parser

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

func TestOracle_TargetSyntaxMatchesHledger(t *testing.T) {
	path := testutil.RequireHledger(t)
	version := target.FromVersion(cli.NewClient(path, 10*time.Second).Version())

	tests := []struct {
		name    string
		input   string
		validV1 bool
		validV2 bool
	}{
		{"underscore group mark", "2024-01-01 x\n    a  1_000 USD\n    b\n", false, true},
		{"apostrophe group mark", "2024-01-01 x\n    a  1'000 USD\n    b\n", false, true},
		{"decimal mark contradiction", "decimal-mark ,\n2024-01-01 x\n    a  1,000.00 EUR\n    b\n", true, false},
		{"empty account part", "2024-01-01 x\n    a::b  1 USD\n    c\n", true, false},
		{"bad lot subaccount", "2024-01-01 x\n    assets:stocks:{not a lot}  1 USD\n    b\n", true, false},
		{"valid lot subaccount", "2024-01-01 x\n    assets:stocks:{2026-01-15, $-50}  1 USD\n    b\n", true, true},
		{"nested apply year", "Y 1111\napply year 2222\n1/1\nend apply year\n2/2\n", true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := exec.Command(path, "-f", "-", "check")
			cmd.Stdin = strings.NewReader(tt.input)
			hledgerAccepts := cmd.Run() == nil

			want := tt.validV1
			if version.IsV2() {
				want = tt.validV2
			}
			require.Equal(t, want, hledgerAccepts, "hledger %s acceptance", version)

			_, errs := ParseWithContext(tt.input, NewContext(version), nil)
			assert.Equal(t, want, len(errs) == 0, "parser errors: %v", errs)
		})
	}
}

func TestOracle_FixatedCostCompatibility(t *testing.T) {
	path := testutil.RequireHledger(t)
	version := testutil.HledgerTarget(t, path)
	for _, tc := range []struct {
		annotation string
		old, new   bool
	}{
		{"{=$100}", true, false}, {"{{=$100}}", true, false},
		{"@ =$100", false, false}, {"@@ =$100", false, false},
		{"{=} @ $100", true, false}, {"{{=}} @ $100", true, false},
		{"{$100}", true, true},
	} {
		t.Run(tc.annotation, func(t *testing.T) {
			input := "2024-01-01 x\n    a  1 AAPL " + tc.annotation + "\n    b\n"
			cmd := exec.CommandContext(t.Context(), path, "--no-conf", "-f", "-", "check")
			cmd.Stdin = strings.NewReader(input)
			out, err := cmd.CombinedOutput()
			want := tc.old
			if version == target.V201 {
				want = tc.new
				if !want {
					require.Contains(t, string(out), fixatedCostMessage)
				}
			}
			require.Equal(t, want, err == nil, "%s", out)
			_, parseErrs := ParseWithContext(input, NewContext(version), nil)
			assert.Equal(t, want, len(parseErrs) == 0, "%v", parseErrs)
		})
	}
}
