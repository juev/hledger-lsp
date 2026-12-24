package server

import (
	"encoding/csv"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"

	"github.com/juev/hledger-lsp/internal/analyzer"
	"github.com/juev/hledger-lsp/internal/include"
	"github.com/juev/hledger-lsp/internal/target"
	"github.com/juev/hledger-lsp/internal/testutil"
)

func TestOracle_LotConversionInferredGain(t *testing.T) {
	hledger := testutil.RequireHledger(t)
	if testutil.HledgerTarget(t, hledger) != target.V201 {
		t.Skip("requires hledger 2.0.1 conversion semantics")
	}
	const input = `commodity AAPL  ; lots:
2026-01-02 buy
    assets:stock  10 AAPL @@ $1000
    assets:cash
2026-01-03 sell
    assets:stock  -4 AAPL @@ $600
    equity:conversion  4 AAPL
    equity:conversion  $-400
    assets:cash  $600
    revenues:gain  ; прибыль
`
	dir := t.TempDir()
	path := writeWorkspaceFile(t, dir, "main.journal", input)
	read := func() string {
		out, err := exec.CommandContext(t.Context(), hledger, "--no-conf", "-f", path, "print", "-x", "desc:sell").CombinedOutput()
		require.NoError(t, err, "%s", out)
		return string(out)
	}
	before := read()
	require.Contains(t, before, "$-200")
	ts := startWorkspace(t, dir, hledger)
	doc := uri.File(path)
	require.NoError(t, ts.openDocument(doc, input))
	tree := ts.getWorkspaceResolved(doc)
	require.NotNil(t, tree)
	id := firstOccurrenceIDForPath(tree, path)
	replay := ts.cachedReplay(doc, input, tree, id)
	require.Equal(t, "-200", replay.Moved[analyzer.PostingRef{TransactionIndex: 1, PostingIndex: 4}]["$"].String())
	actions := codeActionsOfKind(t, ts, doc, 9, insertInferredAmountKind)
	require.Len(t, actions, 1)
	edited := applyTextEdits(input, actions[0].Edit.Changes[doc])
	require.Contains(t, edited, "; прибыль")
	writeWorkspaceFile(t, dir, "main.journal", edited)
	require.Equal(t, before, read())
}

func TestOracle_LotCostOfInferredPosting(t *testing.T) {
	hledger := testutil.RequireHledger(t)
	for name, journal := range crlfVariants("2024-01-01 покупка\n    активы:акции  10 AAPL {$150}\n    активы:касса  ; 買い物\n") {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := writeWorkspaceFile(t, dir, "main.journal", journal)
			register := func(t *testing.T) string {
				t.Helper()
				output, err := exec.CommandContext(t.Context(), hledger, "-f", path, "register", "активы:касса", "-O", "csv").Output()
				require.NoError(t, err)
				rows, err := csv.NewReader(strings.NewReader(string(output))).ReadAll()
				require.NoError(t, err)
				require.Len(t, rows, 2)
				return rows[1][5]
			}
			want := register(t)
			var quantity, commodity string
			switch want {
			case "-10 AAPL":
				quantity, commodity = "-10", "AAPL"
			case "$-1500":
				quantity, commodity = "-1500", "$"
			default:
				t.Fatalf("unexpected register amount: %s", want)
			}
			ts := startWorkspace(t, dir, hledger)
			settings := ts.getSettings()
			settings.InlayHints.RunningBalances = true
			ts.setSettings(settings)
			docURI := uri.File(path)
			require.NoError(t, ts.openDocument(docURI, journal))
			doc, _ := ts.GetDocument(docURI)
			t.Run("hints", func(t *testing.T) {
				hints, err := ts.InlayHint(t.Context(), &protocol.InlayHintParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
					Range:        protocol.Range{End: protocol.Position{Line: 3}},
				})
				require.NoError(t, err)
				var labels []protocol.InlayHintLabel
				for _, hint := range hints {
					labels = append(labels, hint.Label)
				}
				require.Contains(t, labels, protocol.String(quantity+" "+commodity))
				require.Contains(t, labels, protocol.String("balance: "+quantity+" "+commodity))
			})
			t.Run("balances", func(t *testing.T) {
				balances := ts.cachedBalances(docURI, doc)
				require.Equal(t, quantity, balances["активы:касса"][commodity].String())
				tree := ts.getWorkspaceResolved(docURI)
				require.NotNil(t, tree)
				id := firstOccurrenceIDForPath(tree, path)
				replays := ts.cachedReplaysOf(docURI, doc, tree, []include.OccurrenceID{id})
				require.Equal(t, quantity, replays[id].Moved[analyzer.PostingRef{PostingIndex: 1}][commodity].String())
			})
			t.Run("edit", func(t *testing.T) {
				actions := codeActionsOfKind(t, ts, docURI, 2, insertInferredAmountKind)
				require.Len(t, actions, 1)
				applied := applyTextEdits(doc, actions[0].Edit.Changes[docURI])
				require.Contains(t, applied, "; 買い物")
				writeWorkspaceFile(t, dir, "main.journal", applied)
				require.Contains(t, []string{want, quantity + " " + commodity}, register(t))
			})
		})
	}
}
