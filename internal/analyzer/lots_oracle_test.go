package analyzer

import (
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/cli"
	"github.com/juev/hledger-lsp/internal/target"
	"github.com/juev/hledger-lsp/internal/testutil"
)

func TestOracle_LotTransactionsMatchHledger(t *testing.T) {
	path := testutil.RequireHledger(t)
	if target.FromVersion(cli.NewClient(path, 10*time.Second).Version()) != target.V2 {
		t.Skip("hledger 2 is required for lots")
	}
	tests := []struct {
		name  string
		input string
		valid bool
	}{
		{
			name: "acquire and sell",
			input: `2026-01-01 buy
    assets:broker   10 AAPL {$50}
    assets:cash
2026-02-01 sell
    assets:broker   -4 AAPL {$50} @ $60
    assets:cash     $240
    revenues:gain   $-40
`,
			valid: true,
		},
		{
			name: "not enough lots",
			input: `2026-01-01 buy
    assets:broker   10 AAPL {$50}
    assets:cash
2026-02-01 sell
    assets:broker   -15 AAPL {$50} @ $60
    assets:cash     $900
`,
		},
		{
			name: "transfer",
			input: `commodity 1.00 AAPL  ; lots:
account revenues:gain  ; type: G
2026-01-01 buy
    assets:broker   10 AAPL {$50}
    assets:cash
2026-01-15 move
    assets:broker   -10 AAPL
    assets:other     10 AAPL
2026-02-01 sell
    assets:other    -10 AAPL @ $60
    assets:cash      $600
    revenues:gain    $-100
`,
			valid: true,
		},
		{
			name: "short position",
			input: `commodity 1.00 AAPL  ; lots:
account liabilities:short  ; type: L
account revenues:gain  ; type: G
2026-01-01 short
    liabilities:short   -5 AAPL @ $60
    assets:cash          $300
2026-02-01 cover
    liabilities:short    5 AAPL @ $50
    assets:cash         $-250
    revenues:gain       $-50
`,
			valid: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := exec.Command(path, "-f", "-", "check")
			cmd.Stdin = strings.NewReader(tt.input)
			accepted := cmd.Run() == nil
			require.Equal(t, tt.valid, accepted, "hledger acceptance of:\n%s", tt.input)

			resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: tt.input})
			diagnostics := CheckJournalBalanceWithLots(resolved, decimal.Zero, JournalCheckOptions{Target: target.V2})
			assert.Equal(t, tt.valid, len(diagnostics) == 0, "diagnostics: %#v", diagnostics)
		})
	}
}
