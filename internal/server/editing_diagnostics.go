package server

import (
	"slices"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"

	"github.com/juev/hledger-lsp/internal/analyzer"
	"github.com/juev/hledger-lsp/internal/document"
	"github.com/juev/hledger-lsp/internal/filetype"
)

// EditingLineParams identifies the edited line in a specific buffer version. A
// nil Line ends the edit without changing the buffer.
type EditingLineParams struct {
	TextDocument struct {
		URI     uri.URI `json:"uri"`
		Version *int32  `json:"version"`
	} `json:"textDocument"`
	Line *uint32 `json:"line"`
}

type editingLine struct {
	version uint32
	line    uint32
}

// DidChangeEditingLine records the editor's transient display state.
func (s *Server) DidChangeEditingLine(params EditingLineParams) {
	uri, version := params.TextDocument.URI, params.TextDocument.Version
	if version == nil || uint32(*version) != s.documentVersion(uri) || !filetype.IsJournalPath(uriToPath(uri)) {
		return
	}
	text, open := s.documents.rope(uri)
	if !open {
		return
	}
	if params.Line == nil {
		if _, active := s.editingLines.LoadAndDelete(uri); !active {
			return
		}
	} else {
		if int64(*params.Line) >= int64(text.LineCount()) {
			return
		}
		edit := editingLine{version: uint32(*version), line: *params.Line}
		if previous, ok := s.editingLines.Swap(uri, edit); ok && previous == edit {
			return
		}
	}
	s.scheduleEditingDiagnostics(uri, text, uint32(*version))
}

func (s *Server) scheduleEditingDiagnostics(uri uri.URI, text *document.Text, version uint32) {
	var revision uint64
	if s.workspace != nil {
		revision = s.workspace.ContentRevision(uriToPath(uri))
	}
	s.scheduleDiagnostics(uri, text, version, revision)
}

// filterEditingDiagnostics only changes publication, not analysis or quick fixes.
func (s *Server) filterEditingDiagnostics(uri uri.URI, version uint32, content string, set []protocol.Diagnostic) []protocol.Diagnostic {
	value, active := s.editingLines.Load(uri)
	if !active || len(set) == 0 || content == "" {
		return set
	}
	edit, ok := value.(editingLine)
	if !ok || edit.version != version {
		return set
	}

	// An omitted amount can produce errors on two postings. Suppress those
	// coupled verdicts, not independent errors elsewhere in the transaction.
	journal, _ := s.cachedJournal(uri, content)
	var txStart, txEnd uint32
	inTransaction := false
	for _, tx := range journal.Transactions {
		start, end := uint32(tx.Range.Start.Line-1), uint32(tx.Range.End.Line-1)
		if tx.Range.End.Column > 1 {
			end++
		}
		if start <= edit.line && edit.line < end {
			txStart, txEnd, inTransaction = start, end, true
			break
		}
	}
	return slices.DeleteFunc(set, func(diag protocol.Diagnostic) bool {
		if diag.Severity != protocol.DiagnosticSeverityError {
			return false
		}
		start, end := diag.Range.Start.Line, diag.Range.End.Line
		if edit.line == start || (start < edit.line && (edit.line < end || edit.line == end && diag.Range.End.Character > 0)) {
			return true
		}
		code, _ := diag.Code.(protocol.String)
		return inTransaction && txStart <= start && start < txEnd &&
			(code == analyzer.CodeUnbalanced || code == analyzer.CodeMultipleInferred)
	})
}
