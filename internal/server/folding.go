package server

import (
	"context"
	"strings"

	"go.lsp.dev/protocol"

	"github.com/juev/hledger-lsp/internal/ast"
	"github.com/juev/hledger-lsp/internal/filetype"
	"github.com/juev/hledger-lsp/internal/rules"
	"github.com/juev/hledger-lsp/internal/target"
	"github.com/juev/hledger-lsp/internal/textutil"
)

func (s *Server) FoldingRanges(ctx context.Context, params *protocol.FoldingRangeParams) ([]protocol.FoldingRange, error) {
	if !s.featureEnabled(func(f featureSettings) bool { return f.FoldingRanges }) {
		return nil, nil
	}

	doc, ok := s.GetDocument(params.TextDocument.URI)
	if !ok {
		return nil, nil
	}

	if doc == "" {
		return []protocol.FoldingRange{}, nil
	}

	if filetype.IsRules(string(params.TextDocument.URI)) {
		return rulesFoldingRangesFor(doc, s.getSettings().Target), nil
	}

	journal, _ := s.cachedJournal(params.TextDocument.URI, doc)

	var ranges []protocol.FoldingRange

	ranges = append(ranges, findTransactionFolds(journal)...)
	// The line scanners match keywords at the start of a line, and folds carry
	// line numbers only, so the mark that may start line 1 is dropped first.
	lineText := strings.TrimPrefix(doc, textutil.BOM)
	ranges = append(ranges, findDirectiveFolds(lineText)...)
	ranges = append(ranges, findCommentBlockFolds(lineText)...)
	ranges = append(ranges, findCommentDirectiveFolds(lineText)...)

	return ranges, nil
}

func rulesFoldingRanges(doc string) []protocol.FoldingRange {
	return rulesFoldingRangesFor(doc, target.V1)
}

func rulesFoldingRangesFor(doc string, version target.Target) []protocol.FoldingRange {
	rf, _ := rules.ParseForTarget(doc, version)
	ruleRanges := rules.FoldingRanges(rf)
	result := make([]protocol.FoldingRange, 0, len(ruleRanges))
	for _, r := range ruleRanges {
		kind := protocol.FoldingRangeKindRegion
		if r.Kind == rules.FoldingKindComment {
			kind = protocol.FoldingRangeKindComment
		}
		result = append(result, protocol.FoldingRange{
			StartLine: r.StartLine,
			EndLine:   r.EndLine,
			Kind:      kind,
		})
	}
	return result
}

func findTransactionFolds(journal *ast.Journal) []protocol.FoldingRange {
	if journal == nil {
		return nil
	}
	var ranges []protocol.FoldingRange

	appendFold := func(rng ast.Range, postings int) {
		if postings == 0 {
			return
		}

		startLine := uint32(rng.Start.Line - 1)
		endLine := uint32(rng.End.Line - 1)
		if endLine <= startLine {
			return
		}

		ranges = append(ranges, protocol.FoldingRange{
			StartLine: startLine,
			EndLine:   endLine,
			Kind:      protocol.FoldingRangeKindRegion,
		})
	}

	for i := range journal.Transactions {
		appendFold(journal.Transactions[i].Range, len(journal.Transactions[i].Postings))
	}
	// Periodic transactions and auto posting rules are blocks of postings too.
	for i := range journal.PeriodicTransactions {
		appendFold(journal.PeriodicTransactions[i].Range, len(journal.PeriodicTransactions[i].Postings))
	}
	for i := range journal.AutoPostingRules {
		appendFold(journal.AutoPostingRules[i].Range, len(journal.AutoPostingRules[i].Postings))
	}

	return ranges
}

func findDirectiveFolds(content string) []protocol.FoldingRange {
	lines := strings.Split(content, "\n")
	var ranges []protocol.FoldingRange

	for i := 0; i < len(lines); i++ {
		line := lines[i]

		if !isDirectiveLine(line) {
			continue
		}

		startLine := i
		endLine := i

		for j := i + 1; j < len(lines); j++ {
			nextLine := lines[j]
			if strings.HasPrefix(nextLine, " ") || strings.HasPrefix(nextLine, "\t") {
				if strings.TrimSpace(nextLine) != "" {
					endLine = j
				}
			} else {
				break
			}
		}

		if endLine > startLine {
			ranges = append(ranges, protocol.FoldingRange{
				StartLine: uint32(startLine),
				EndLine:   uint32(endLine),
				Kind:      protocol.FoldingRangeKindRegion,
			})
		}
	}

	return ranges
}

func isDirectiveLine(line string) bool {
	directives := []string{
		"account ", "commodity ", "decimal-mark ", "include ", "alias ",
		"payee ", "P ", "D ", "Y ", "tag ",
	}

	trimmed := strings.TrimLeft(line, " \t")
	for _, d := range directives {
		if strings.HasPrefix(trimmed, d) {
			return true
		}
	}
	return false
}

func findCommentDirectiveFolds(content string) []protocol.FoldingRange {
	lines := strings.Split(content, "\n")
	var ranges []protocol.FoldingRange

	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])

		// Match "comment" directive: exactly "comment" or "comment" followed by whitespace
		if trimmed != "comment" && !strings.HasPrefix(trimmed, "comment ") && !strings.HasPrefix(trimmed, "comment\t") {
			continue
		}

		startLine := i
		endLine := len(lines) - 1 // default: unterminated → fold to end of file

		for j := i + 1; j < len(lines); j++ {
			endTrimmed := strings.TrimSpace(lines[j])
			if endTrimmed == "end comment" || strings.HasPrefix(endTrimmed, "end comment ") || strings.HasPrefix(endTrimmed, "end comment\t") {
				endLine = j
				break
			}
		}

		// Skip trailing empty lines for unterminated blocks
		for endLine > startLine && strings.TrimSpace(lines[endLine]) == "" {
			endLine--
		}

		if endLine > startLine {
			ranges = append(ranges, protocol.FoldingRange{
				StartLine: uint32(startLine),
				EndLine:   uint32(endLine),
				Kind:      protocol.FoldingRangeKindComment,
			})
		}

		i = endLine
	}

	return ranges
}

func findCommentBlockFolds(content string) []protocol.FoldingRange {
	lines := strings.Split(content, "\n")
	var ranges []protocol.FoldingRange

	i := 0
	for i < len(lines) {
		line := strings.TrimSpace(lines[i])

		if !strings.HasPrefix(line, ";") && !strings.HasPrefix(line, "#") {
			i++
			continue
		}

		startLine := i
		endLine := i

		for j := i + 1; j < len(lines); j++ {
			nextLine := strings.TrimSpace(lines[j])
			if strings.HasPrefix(nextLine, ";") || strings.HasPrefix(nextLine, "#") {
				endLine = j
			} else {
				break
			}
		}

		if endLine > startLine {
			ranges = append(ranges, protocol.FoldingRange{
				StartLine: uint32(startLine),
				EndLine:   uint32(endLine),
				Kind:      protocol.FoldingRangeKindComment,
			})
		}

		i = endLine + 1
	}

	return ranges
}
