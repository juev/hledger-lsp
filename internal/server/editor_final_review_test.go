package server

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// The lot subaccount cost is written as an amount of the transaction, so an
// inferred amount of that commodity must keep its currency symbol instead of
// reading back as a bare number with no D directive behind it.
func TestEditorReview_SubaccountCostInferredEditRetainsCurrency(t *testing.T) {
	dir := t.TempDir()
	writeWorkspaceFile(t, dir, "main.journal", "commodity INR 1,000.00\ninclude sub.journal\n")
	const sub = `2026-01-01
    assets:broker:{2026-01-01, INR 3,268}  2 AAA
    equity
`
	path := writeWorkspaceFile(t, dir, "sub.journal", sub)
	ts := startWorkspace(t, dir, hledgerVersionBinary(t, "2.0.1"))
	doc := uri.File(path)
	require.NoError(t, ts.openDocument(doc, sub))

	actions := codeActionsOfKind(t, ts, doc, 2, insertInferredAmountKind)
	require.Len(t, actions, 1)
	edits := actions[0].Edit.Changes[doc]
	require.Len(t, edits, 1)
	assert.Equal(t, "INR -6,536.00", strings.TrimSpace(edits[0].NewText),
		"the inferred amount must keep INR, the currency of the lot subaccount cost")
}

// A conversion transaction can have the right lot basis and realised gain and
// still be unbalanced on its own, for example when cash does not match the
// disposal proceeds. The history-replayed gain is not an inferred amount the
// editor may insert or hint for, while an ordinary transaction beside it keeps
// its own inferred amount.
func TestEditorReview_UnbalancedConversionOffersNoHistoryInferredAmount(t *testing.T) {
	const content = `commodity AAPL  ; lots:
account revenues:gain  ; type: G
2026-01-02 buy
    assets:stock  10 AAPL @@ $1000
    assets:cash
2026-01-03 sell
    assets:stock  -4 AAPL @@ $600
    equity:conversion  4 AAPL
    equity:conversion  $-400
    assets:cash  $650
    revenues:gain

2026-01-04 ordinary
    expenses:food  $10
    assets:cash
`
	ts, doc, _ := reviewServer(t, content)
	tree := ts.getWorkspaceResolved(doc)
	require.NotNil(t, tree)
	diags := ts.journalDiagnostics(tree, false)
	var unbalanced bool
	for _, diag := range diags {
		assert.False(t, strings.HasPrefix(diag.Code, "LOT_"), "unexpected lot diagnostic: %#v", diag)
		if diag.Code == "UNBALANCED" {
			unbalanced = true
		}
	}
	require.True(t, unbalanced, "fixture must be independently unbalanced: %#v", diags)

	assert.Empty(t, codeActionsOfKind(t, ts, doc, 10, insertInferredAmountKind),
		"the history-replayed gain must not be offered as an inferred edit")
	actions := codeActionsOfKind(t, ts, doc, 14, insertInferredAmountKind)
	require.Len(t, actions, 1, "an ordinary transaction keeps its inferred edit")

	hints, err := ts.InlayHint(context.Background(), &protocol.InlayHintParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: doc},
		Range:        protocol.Range{End: protocol.Position{Line: 20}},
	})
	require.NoError(t, err)
	byLine := make(map[uint32][]string)
	for _, hint := range hints {
		byLine[hint.Position.Line] = append(byLine[hint.Position.Line], strings.TrimSpace(fmt.Sprint(hint.Label)))
	}
	assert.Empty(t, byLine[10], "the invalid conversion must show no inferred hint")
	assert.Contains(t, byLine[14], "-10 $", "the ordinary transaction keeps its inferred hint")
}

// The same transaction can be valid in one include root and invalid in another:
// the first root buys the lot at $10, matching the sale's $10 conversion basis,
// while the second buys at $10.1. The primary root therefore infers a gain of
// $-5, but the other root has no valid effect. Showing the single valid value
// unqualified, or offering its edit, would read as unconditional, so both are
// suppressed while an unrelated transaction stays eligible.
func TestEditorReview_RepeatedIncludeAcrossRootsInvalidEffectSuppressesUnqualifiedHintAndEdit(t *testing.T) {
	const sale = `2026-01-01 sell
    assets:stock  -1 AAA @@ $15
    equity:conversion  1 AAA
    equity:conversion  $-10
    assets:cash  $15
    revenues:gain

2026-01-02 ordinary
    expenses:food  $10
    assets:cash
`
	root := func(amount string) string {
		return fmt.Sprintf(`commodity AAA  ; lots:
2026-01-01 buy
    assets:stock  1 AAA @ %s
    assets:cash
include sale.journal
`, amount)
	}
	tests := []struct {
		name      string
		roots     map[string]string
		wantTrees int
		wantGain  bool
	}{
		{
			name:      "valid root only",
			roots:     map[string]string{"a-root.journal": root("$10")},
			wantTrees: 1,
			wantGain:  true,
		},
		{
			name:      "invalid root only",
			roots:     map[string]string{"a-root.journal": root("$10.1")},
			wantTrees: 1,
			wantGain:  false,
		},
		{
			name: "primary valid second invalid",
			roots: map[string]string{
				"a-root.journal": root("$10"),
				"b-root.journal": root("$10.1"),
			},
			wantTrees: 2,
			wantGain:  false,
		},
		{
			name: "primary invalid second valid",
			roots: map[string]string{
				"a-root.journal": root("$10.1"),
				"b-root.journal": root("$10"),
			},
			wantTrees: 2,
			wantGain:  false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, content := range tt.roots {
				writeWorkspaceFile(t, dir, name, content)
			}
			path := writeWorkspaceFile(t, dir, "sale.journal", sale)
			ts := startWorkspace(t, dir, hledgerVersionBinary(t, "2.0.1"))
			doc := uri.File(path)
			require.NoError(t, ts.openDocument(doc, sale))
			require.Len(t, ts.workspace.GetIncludeTreesForFile(path), tt.wantTrees,
				"the workspace must own the shared document through every root")

			hints, err := ts.InlayHint(context.Background(), &protocol.InlayHintParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: doc},
				Range:        protocol.Range{End: protocol.Position{Line: 20}},
			})
			require.NoError(t, err)
			byLine := make(map[uint32][]string)
			for _, hint := range hints {
				byLine[hint.Position.Line] = append(byLine[hint.Position.Line], strings.TrimSpace(fmt.Sprint(hint.Label)))
			}

			gainEdits := codeActionsOfKind(t, ts, doc, 5, insertInferredAmountKind)
			if tt.wantGain {
				require.NotEmpty(t, byLine[5], "the valid control shows its inferred gain")
				assert.Equal(t, []string{"-5 $"}, byLine[5])
				require.Len(t, gainEdits, 1)
				assert.Contains(t, gainEdits[0].Title, "(-$5)")
			} else {
				assert.Empty(t, byLine[5], "the invalid interpretation must not leave an unqualified hint")
				assert.Empty(t, gainEdits, "the invalid interpretation must not leave an unqualified edit")
			}

			assert.NotEmpty(t, byLine[9], "an unrelated transaction keeps its inferred hint")
			assert.Len(t, codeActionsOfKind(t, ts, doc, 9, insertInferredAmountKind), 1,
				"an unrelated transaction keeps its inferred edit")
		})
	}
}
