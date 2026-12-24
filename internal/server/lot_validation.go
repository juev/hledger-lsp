package server

import (
	"strings"

	"go.lsp.dev/uri"

	"github.com/juev/hledger-lsp/internal/analyzer"
	"github.com/juev/hledger-lsp/internal/ast"
	"github.com/juev/hledger-lsp/internal/include"
)

// isLotValidationCode reports whether a diagnostic marks a lot replay verdict
// whose transaction-local inference or balance edit would be misleading.
func isLotValidationCode(code string) bool {
	return strings.HasPrefix(code, "LOT_")
}

// isInferenceBlockerCode reports whether a diagnostic marks a transaction whose
// inferred amount would be misleading: either its lot replay failed, or the
// transaction is unbalanced independently of the history-replayed amounts.
func isInferenceBlockerCode(code string) bool {
	return isLotValidationCode(code) || code == analyzer.CodeUnbalanced
}

func astRangesOverlap(a, b ast.Range) bool {
	if a.Start.Offset == a.End.Offset || b.Start.Offset == b.End.Offset {
		return false
	}
	return a.Start.Offset < b.End.Offset && b.Start.Offset < a.End.Offset
}

// transactionHasLotValidationDiagnostic reports whether the affected
// transaction carries a lot validation error in the current include tree.
// Suppression stays scoped to that transaction rather than disabling edits
// globally.
func (s *Server) transactionHasLotValidationDiagnostic(docURI uri.URI, doc string, journal *ast.Journal, tx *ast.Transaction) bool {
	return s.transactionHasDiagnostic(docURI, doc, journal, tx, isLotValidationCode)
}

// transactionHasInferenceBlocker reports whether the transaction carries a
// diagnostic that makes its history-dependent inferred amount unreliable.
func (s *Server) transactionHasInferenceBlocker(docURI uri.URI, doc string, journal *ast.Journal, tx *ast.Transaction) bool {
	return s.transactionHasDiagnostic(docURI, doc, journal, tx, isInferenceBlockerCode)
}

func (s *Server) transactionHasDiagnostic(docURI uri.URI, doc string, journal *ast.Journal, tx *ast.Transaction, matches func(string) bool) bool {
	path := uriToPath(docURI)
	var trees []*include.ResolvedJournal
	if s.workspace != nil && path != "" {
		for _, tree := range s.workspace.GetIncludeTreesForFile(path) {
			if tree.Resolved != nil {
				trees = append(trees, tree.Resolved)
			}
		}
	}
	if len(trees) == 0 {
		resolved := s.getWorkspaceResolved(docURI)
		if resolved == nil {
			if parsed := s.cachedParse(docURI, doc); parsed != nil {
				resolved = parsed.resolved
			}
		}
		if resolved == nil && journal != nil {
			resolved = &include.ResolvedJournal{Primary: journal}
		}
		if resolved != nil {
			trees = append(trees, resolved)
		}
	}
	for _, resolved := range trees {
		for _, diag := range s.journalDiagnostics(resolved, false) {
			if !matches(diag.Code) {
				continue
			}
			if diag.Path != "" && diag.Path != path {
				continue
			}
			if astRangesOverlap(diag.Range, tx.Range) {
				return true
			}
		}
	}
	return false
}
