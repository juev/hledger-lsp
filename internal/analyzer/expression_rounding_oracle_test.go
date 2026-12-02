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

func TestOracle_AmountExpressionRoundingHintMatchesHledger(t *testing.T) {
	path := testutil.RequireHledger(t)
	if target.FromVersion(cli.NewClient(path, 10*time.Second).Version()) != target.V2 {
		t.Skip("hledger 2 is required for amount expressions")
	}

	tests := []struct {
		name     string
		input    string
		wantHint bool
	}{
		{
			name: "rounded split",
			input: `2026-01-01
    assets          $-100
    expenses:dining  ($100/3)
    expenses:receivable:a  ($100/3)
    expenses:receivable:b  ($100/3)
`,
			wantHint: true,
		},
		{
			name: "rounding did not change the result",
			input: `2026-01-01
    a    $10.00 * 0.15
    b    $-1.49
`,
		},
		{
			name: "rounded balanced virtual group",
			input: `2026-01-01
    a      $1
    b      $-1
    [c]    $10 / 4
    [d]    $-3
`,
			wantHint: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := exec.Command(path, "-f", "-", "check")
			cmd.Stdin = strings.NewReader(tt.input)
			output, err := cmd.CombinedOutput()
			require.Error(t, err, "hledger must reject the unbalanced journal")
			assert.Equal(t, tt.wantHint, strings.Contains(string(output), "calculated with * or / are rounded"), "hledger output:\n%s", output)

			result := analyzeTarget2(t, tt.input)
			require.Len(t, result.Diagnostics, 1)
			assert.Equal(t, tt.wantHint, strings.Contains(result.Diagnostics[0].Message, "calculated with * or / are rounded"))
		})
	}
}
