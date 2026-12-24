package server

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"

	"github.com/juev/hledger-lsp/internal/analyzer"
	"github.com/juev/hledger-lsp/internal/target"
)

func reviewServer(t *testing.T, content string) (*testServer, uri.URI, string) {
	t.Helper()
	dir := t.TempDir()
	path := writeWorkspaceFile(t, dir, "main.journal", content)
	ts, doc := formatServerForTarget(t, target.V201, dir, path, content)
	return ts, doc, path
}

func TestReviewReplay_InvalidLotTransactionsOfferNoMisleadingEdits(t *testing.T) {
	t.Run("elided gain in revenue account gets no inferred amount", func(t *testing.T) {
		const content = `commodity AAPL  ; lots:
account revenues:ordinary  ; type: R
account revenues:gain  ; type: G
2026-01-02 buy
    assets:stock  10 AAPL @@ $1000
    assets:cash
2026-01-03 sell
    assets:stock  -4 AAPL @@ $600
    equity:conversion  4 AAPL
    equity:conversion  $-400
    assets:cash  $600
    revenues:ordinary

2026-01-04 ordinary
    expenses:food  $10
    assets:cash
`
		ts, doc, _ := reviewServer(t, content)
		tree := ts.getWorkspaceResolved(doc)
		require.NotNil(t, tree)
		diags := ts.journalDiagnostics(tree, false)
		codes := make([]string, 0, len(diags))
		for _, diag := range diags {
			codes = append(codes, diag.Code)
		}
		require.Contains(t, codes, analyzer.CodeLotGainMismatch, "diagnostics: %#v", diags)
		assert.Empty(t, codeActionsOfKind(t, ts, doc, 11, insertInferredAmountKind))
		assert.Len(t, codeActionsOfKind(t, ts, doc, 15, insertInferredAmountKind), 1,
			"suppression is scoped to the invalid transaction")
	})

	t.Run("wrong conversion basis gets no balance quickfix", func(t *testing.T) {
		const content = `commodity AAPL  ; lots:
account revenues:gain  ; type: G
2026-01-02 buy
    assets:stock  10 AAPL @@ $1000
    assets:cash

2026-01-03 sell
    assets:stock  -4 AAPL @@ $600
    equity:conversion  4 AAPL
    equity:conversion  $-600
    assets:cash  $600
    revenues:gain  $-200
`
		ts, doc, path := reviewServer(t, content)
		tree := ts.getWorkspaceResolved(doc)
		require.NotNil(t, tree)
		journalDiags := ts.journalDiagnostics(tree, false)
		var wrongBasis bool
		for _, diag := range journalDiags {
			if diag.Code == analyzer.CodeLotBasisMismatch {
				wrongBasis = true
			}
		}
		require.True(t, wrongBasis, "diagnostics: %#v", journalDiags)

		diagnostics := ts.analyze(doc, path, content)
		actions, err := codeActionsForDiagnostics(ts, doc, diagnostics)
		require.NoError(t, err)
		_, err = findQuickFixByDiagnosticCode(actions, "UNBALANCED")
		assert.Error(t, err, "wrong basis must suppress the balance quickfix")
		for _, action := range actions {
			if action.Kind != nil && *action.Kind == protocol.CodeActionKindQuickFix && len(action.Diagnostics) > 0 &&
				diagnosticCodeString(action.Diagnostics[0].Code) == "UNBALANCED" {
				t.Fatalf("unexpected balance quickfix: %s", action.Title)
			}
		}
	})
}
