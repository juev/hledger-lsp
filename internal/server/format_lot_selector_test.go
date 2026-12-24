package server

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.lsp.dev/uri"
)

func TestFormatPreservesLotSelectorPrecision(t *testing.T) {
	input := strings.Join([]string{"commodity $1,000.00", "2026-02-01 Продажа", "  assets:a  -1 AAA {$46} @ $50.00", "  assets:c", ""}, "\r\n")
	dir := t.TempDir()
	path := writeWorkspaceFile(t, dir, "main.journal", input)
	ts := startWorkspace(t, dir, hledgerVersionBinary(t, "2.0.1"))
	doc := uri.File(path)
	require.NoError(t, ts.openDocument(doc, input))
	once := formatted(t, ts, doc)
	assert.Contains(t, once, "{$46}")
	ts.documents.Store(doc, once)
	assert.Equal(t, once, formatted(t, ts, doc))
}
