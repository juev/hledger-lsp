package formatter

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/target"
	"github.com/juev/hledger-lsp/internal/testutil"
)

const lotSelectorJournal = `commodity $1,000.00
commodity AAA  ; lots:
2026-01-01 buy
    assets:a  1 AAA @ $45.56
    assets:c
2026-01-02 buy
    assets:a  1 AAA @ $46.00
    assets:c
2026-02-01 Продажа
    assets:a  -1 AAA {$46} @ $50.00
    assets:c
`

func TestFormatDocument_PreservesLotSelectorPrecision(t *testing.T) {
	once := formatForTargetOracle(t, target.V2, lotSelectorJournal)
	assert.Contains(t, once, "{$46}")
	assert.Equal(t, once, formatForTargetOracle(t, target.V2, once))
}

func TestFormatDocument_AlignsRawLotDecimalCommas(t *testing.T) {
	input := `commodity 1.000,00 EUR
2026-02-01 Продажа
    assets:lot  -1 AAA {1,2 EUR} @ 50 EUR
    assets:lot  -1 AAA {12,34 EUR} @ 50 EUR
    assets:cash
`
	once := formatForTargetOracle(t, target.V201, input)
	lines := strings.Split(once, "\n")
	for index, selector := range []string{"{1,2 EUR}", "{12,34 EUR}"} {
		require.Contains(t, lines[index+2], selector)
	}
	assert.Equal(t, strings.IndexByte(lines[2], ','), strings.IndexByte(lines[3], ','), "%s", once)
	assert.Equal(t, once, formatForTargetOracle(t, target.V201, once))
}

func TestOracle_FormattingPreservesSelectedLotAndGain(t *testing.T) {
	hledger := testutil.RequireHledger(t)
	version := testutil.HledgerTarget(t, hledger)
	if !version.IsV2() {
		t.Skip("requires hledger 2 lot tracking")
	}
	formatted := formatForTargetOracle(t, version, lotSelectorJournal)
	for _, args := range [][]string{{"print", "-x", "date:2026-02"}, {"bal", "type:G", "-N"}} {
		read := func(input string) string {
			cmd := exec.Command(hledger, append([]string{"--no-conf", "-f", "-"}, args...)...)
			cmd.Stdin = strings.NewReader(input)
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", out)
			return string(out)
		}
		before := read(lotSelectorJournal)
		assert.Contains(t, before, "$-4.44")
		if args[0] == "print" {
			assert.Contains(t, before, "{2026-01-01, $45.56}")
		}
		assert.Equal(t, before, read(formatted))
	}
}
