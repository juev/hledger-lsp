package main

import (
	"context"
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"

	"github.com/juev/hledger-lsp/internal/lsputil"
	"github.com/juev/hledger-lsp/internal/server"
)

func TestLSPWire_EditingLineDiagnostics(t *testing.T) {
	for name, newline := range map[string]string{"LF": "\n", "CRLF": "\r\n"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), harnessFailureBound)
			defer cancel()
			serverPipe, clientPipe := net.Pipe()
			_, serverConn, _, _ := newServerConnection(ctx, serverPipe, server.NewServer())
			diagnostics := make(chan protocol.PublishDiagnosticsParams, 8)
			_, conn, client := protocol.NewClient(ctx, &testClient{diagnostics: diagnostics}, jsonrpc2.NewStream(clientPipe))
			t.Cleanup(func() { requireWireClosed(t, conn, serverConn) })
			_, err := client.Initialize(ctx, &protocol.InitializeParams{})
			require.NoError(t, err)
			require.NoError(t, client.Initialized(ctx, &protocol.InitializedParams{}))

			doc := protocol.TextDocumentIdentifier{URI: uri.URI("file:///editing-diagnostics.journal")}
			posting := "    расходы:еда"
			amount := "  $10.00"
			text := strings.Join([]string{
				"2024-01-15 Lunch", posting + amount, "    assets:cash",
				"    (memo)  $1  ; date:2024-02-31", "",
				"2024-01-16 Other", "    expenses:food  $5", "    assets:cash  $-4", "",
			}, newline)
			require.NoError(t, client.DidOpen(ctx, &protocol.DidOpenTextDocumentParams{
				TextDocument: protocol.TextDocumentItem{URI: doc.URI, Version: 1, Text: text},
			}))
			assertDiagnostics := func(version int32, expected ...string) {
				t.Helper()
				select {
				case published := <-diagnostics:
					require.Equal(t, doc.URI, published.URI)
					actualVersion, ok := published.Version.Get()
					require.True(t, ok)
					require.Equal(t, version, actualVersion)
					actual := make([]string, 0, len(published.Diagnostics))
					for _, diagnostic := range published.Diagnostics {
						actual = append(actual, fmt.Sprintf("%v:%d", diagnostic.Code, diagnostic.Range.Start.Line))
					}
					require.ElementsMatch(t, expected, actual)
				case <-ctx.Done():
					t.Fatalf("no diagnostics for version %d: %v", version, ctx.Err())
				}
			}
			edit := func(version int32, oldSuffix, newSuffix string) {
				t.Helper()
				require.NoError(t, client.DidChange(ctx, &protocol.DidChangeTextDocumentParams{
					TextDocument: protocol.VersionedTextDocumentIdentifier{TextDocumentIdentifier: doc, Version: version},
					ContentChanges: []protocol.TextDocumentContentChangeEvent{&protocol.TextDocumentContentChangePartial{
						Range: protocol.Range{
							Start: protocol.Position{Line: 1, Character: uint32(lsputil.UTF16Len(posting))},
							End:   protocol.Position{Line: 1, Character: uint32(lsputil.UTF16Len(posting + oldSuffix))},
						},
						Text: newSuffix,
					}},
				}))
			}
			setEditingLine := func(version int32, line *uint32) {
				t.Helper()
				require.NoError(t, conn.Notify(ctx, "hledger/didChangeEditingLine", map[string]any{
					"textDocument": map[string]any{"uri": doc.URI, "version": version}, "line": line,
				}))
			}

			assertDiagnostics(1, "INVALID_DATE_TAG:3", "UNBALANCED:5")

			line := uint32(1)
			edit(2, amount, "")
			setEditingLine(2, &line)
			assertDiagnostics(2, "INVALID_DATE_TAG:3", "UNBALANCED:5")

			setEditingLine(2, nil) // The cursor moved; there was no didChange.
			assertDiagnostics(2, "MULTIPLE_INFERRED:1", "MULTIPLE_INFERRED:2", "INVALID_DATE_TAG:3", "UNBALANCED:5")

			edit(3, "", " ")
			setEditingLine(2, &line) // A retired buffer version must not hide anything.
			assertDiagnostics(3, "MULTIPLE_INFERRED:1", "MULTIPLE_INFERRED:2", "INVALID_DATE_TAG:3", "UNBALANCED:5")
			setEditingLine(3, &line)
			assertDiagnostics(3, "INVALID_DATE_TAG:3", "UNBALANCED:5")
			require.NoError(t, client.DidSave(ctx, &protocol.DidSaveTextDocumentParams{TextDocument: doc}))
			assertDiagnostics(3, "MULTIPLE_INFERRED:1", "MULTIPLE_INFERRED:2", "INVALID_DATE_TAG:3", "UNBALANCED:5")

			edit(4, " ", "  12 USD")
			setEditingLine(4, &line)
			assertDiagnostics(4, "INVALID_DATE_TAG:3", "UNBALANCED:5")
			setEditingLine(4, nil)
			assertDiagnostics(4, "INVALID_DATE_TAG:3", "UNBALANCED:5")
		})
	}
}
