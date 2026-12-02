package server

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

func TestOracle_InferredAmountDoesNotTightenHledger2Precision(t *testing.T) {
	hledger := hledger2Path(t)
	dir := t.TempDir()
	const journal = "2024-01-01 x\n    a  1 EUR @ 1.00 USD\n    b\n    [c]  1 EUR @ 1.006 USD\n    [d]  -1 USD\n"
	path := writeWorkspaceFile(t, dir, "main.journal", journal)
	require.True(t, hledgerFileAccepted(hledger, path))
	ts := startWorkspace(t, dir, hledger)
	diagnostics, err := ts.openAndWait(uri.File(path), journal)
	require.NoError(t, err)
	require.Empty(t, diagnosticCodes(diagnostics))
}

func TestOracle_Hledger2QuickFixChecksEveryOccurrence(t *testing.T) {
	hledger := hledger2Path(t)
	dir := t.TempDir()
	main := writeWorkspaceFile(t, dir, "main.journal", "include first.journal\ninclude second.journal\n")
	writeWorkspaceFile(t, dir, "first.journal", "decimal-mark .\ninclude shared.journal\n")
	writeWorkspaceFile(t, dir, "second.journal", "decimal-mark ,\ninclude shared.journal\n")
	const shared = "2024-01-01 buy\n    a  10 AAPL {$150}\n    b  $-1400\n    c  0 EUR @ 1 USD\n"
	path := writeWorkspaceFile(t, dir, "shared.journal", shared)
	require.False(t, hledgerFileAccepted(hledger, main))
	ts := startWorkspace(t, dir, hledger)
	docURI := uri.File(path)
	require.NoError(t, ts.openDocument(docURI, shared))
	require.Len(t, ts.occurrenceReadings(docURI, shared), 2)
	actions := codeActionsOfKind(t, ts, docURI, 2, protocol.CodeActionKindQuickFix)
	require.Len(t, actions, 1)
	applied := applyTextEdits(shared, actions[0].Edit.Changes[docURI])
	require.Contains(t, applied, "$-1500")
	writeWorkspaceFile(t, dir, "shared.journal", applied)
	require.True(t, hledgerFileAccepted(hledger, main), applied)
}

func TestOracle_Hledger2QuickFixDoesNotRewriteAnExpression(t *testing.T) {
	hledger := hledger2Path(t)
	dir := t.TempDir()
	const journal = "2024-01-01 x\n    a  5 USD\n    b  -2 * 2 USD\n"
	path := writeWorkspaceFile(t, dir, "main.journal", journal)
	require.False(t, hledgerFileAccepted(hledger, path))
	ts := startWorkspace(t, dir, hledger)
	docURI := uri.File(path)
	require.NoError(t, ts.openDocument(docURI, journal))
	require.Empty(t, codeActionsOfKind(t, ts, docURI, 2, protocol.CodeActionKindQuickFix))
}
