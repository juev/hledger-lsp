package server

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.lsp.dev/uri"
)

func TestConversionGainKeepsSeparateOccurrenceHistories(t *testing.T) {
	dir := t.TempDir()
	writeWorkspaceFile(t, dir, "main.journal", `commodity AAA  ; lots:
2026-01-01 buy first
    assets:stock  1 AAA @ $10
    assets:cash
include sale.journal
2026-01-01 buy second
    assets:stock  1 AAA @ $10.1
    assets:cash
include sale.journal
`)
	const sale = `2026-01-01 sell
    assets:stock  -1 AAA @@ $15
    equity:conversion  1 AAA
    equity:conversion  $-10
    assets:cash  $15
    revenues:gain
`
	path := writeWorkspaceFile(t, dir, "sale.journal", sale)
	ts := startWorkspace(t, dir, hledgerVersionBinary(t, "2.0.1"))
	doc := uri.File(path)
	require.NoError(t, ts.openDocument(doc, sale))
	readings := ts.occurrenceReadings(doc, sale)
	require.Len(t, readings, 2)
	require.Equal(t, readings[0].tree, readings[1].tree)
	require.True(t, readings[0].context.Equal(readings[1].context))
	first, second := ts.cachedPostingEffects(doc, sale), readings[1].other.postingEffects()
	require.Len(t, first, 5)
	require.Len(t, second, 5)
	assert.Equal(t, "-5", first[4].InferredAmounts["$"].String())
	assert.Empty(t, second[4].InferredAmounts, "the second lot's $10.1 basis does not match $10")
	assert.Empty(t, codeActionsOfKind(t, ts, doc, 5, insertInferredAmountKind))
}
