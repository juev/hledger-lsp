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

func TestOracle_AmountExpressionsMatchHledger(t *testing.T) {
	path := testutil.RequireHledger(t)
	if target.FromVersion(cli.NewClient(path, 10*time.Second).Version()) != target.V2 {
		t.Skip("hledger 2 is required for amount expressions")
	}
	tests := []struct {
		input string
		valid bool
	}{
		{"2024-01-01 x\n    a  $10.00 + $2.50\n    b\n", true},
		{"2024-01-01 x\n    a  ($100.00 + $15.00) / 3\n    b\n", true},
		{"2024-01-01 x\n    a  9/$3\n    b\n", true},
		{"2024-01-01 x\n    a  1 GBP @ (1/1.14 EUR)\n    b\n", true},
		{"2024-01-01 x\n    a  $1 + 1 EUR\n    b\n", false},
		{"2024-01-01 x\n    a  $2 * $1\n    b\n", false},
	}
	for _, tt := range tests {
		cmd := exec.Command(path, "-f", "-", "check")
		cmd.Stdin = strings.NewReader(tt.input)
		accepted := cmd.Run() == nil
		require.Equal(t, tt.valid, accepted, "hledger acceptance of %q", tt.input)

		_, errs := ParseWithContext(tt.input, NewContext(target.V2), nil)
		assert.Equal(t, tt.valid, len(errs) == 0, "parser errors: %v", errs)
	}
}
