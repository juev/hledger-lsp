package server

import (
	"context"
	"path/filepath"

	"go.lsp.dev/protocol"

	"github.com/juev/hledger-lsp/internal/filetype"
	"github.com/juev/hledger-lsp/internal/lsputil"
	"github.com/juev/hledger-lsp/internal/rules"
	"github.com/juev/hledger-lsp/internal/target"
)

func (s *Server) DocumentLink(ctx context.Context, params *protocol.DocumentLinkParams) ([]protocol.DocumentLink, error) {
	if !s.featureEnabled(func(f featureSettings) bool { return f.DocumentLinks }) {
		return nil, nil
	}

	doc, ok := s.GetDocument(params.TextDocument.URI)
	if !ok {
		return nil, nil
	}

	if doc == "" {
		return []protocol.DocumentLink{}, nil
	}

	currentPath := uriToPath(params.TextDocument.URI)
	currentDir := filepath.Dir(currentPath)

	if filetype.IsRules(string(params.TextDocument.URI)) {
		return rulesDocumentLinksFor(doc, currentDir, s.getSettings().Target), nil
	}

	journal, _ := s.cachedJournal(params.TextDocument.URI, doc)
	if journal == nil || len(journal.Includes) == 0 {
		return []protocol.DocumentLink{}, nil
	}

	mapper := lsputil.NewPositionMapper(doc)
	var links []protocol.DocumentLink

	for _, inc := range journal.Includes {
		includePath := inc.Path
		if !filepath.IsAbs(includePath) {
			includePath = filepath.Join(currentDir, includePath)
		}
		includePath = filepath.Clean(includePath)

		target := pathToURI(includePath)

		links = append(links, protocol.DocumentLink{
			Range:  astRangeToLSP(mapper, inc.Range),
			Target: &target,
		})
	}

	return links, nil
}

func rulesDocumentLinksFor(doc, currentDir string, version target.Target) []protocol.DocumentLink {
	rf, _ := rules.ParseForTarget(doc, version)
	ruleLinks := rules.Links(rf, currentDir)
	result := make([]protocol.DocumentLink, 0, len(ruleLinks))
	for _, rl := range ruleLinks {
		target := pathToURI(rl.Path)
		result = append(result, protocol.DocumentLink{
			Range:  *astRangeToProtocol(rl.Range),
			Target: &target,
		})
	}
	return result
}
