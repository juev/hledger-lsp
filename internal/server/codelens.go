package server

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/shopspring/decimal"
	"go.lsp.dev/protocol"

	"github.com/juev/hledger-lsp/internal/analyzer"
	"github.com/juev/hledger-lsp/internal/lsputil"
)

func (s *Server) CodeLens(_ context.Context, params *protocol.CodeLensParams) ([]protocol.CodeLens, error) {
	settings := s.getSettings()
	if !settings.Features.CodeLens {
		return nil, nil
	}

	doc, ok := s.getJournalDoc(params.TextDocument.URI)
	if !ok {
		return nil, nil
	}

	journal, _ := s.cachedJournal(params.TextDocument.URI, doc)
	if len(journal.Transactions) == 0 {
		return nil, nil
	}

	mapper := lsputil.NewPositionMapper(doc)
	lenses := make([]protocol.CodeLens, 0, len(journal.Transactions))

	for i := range journal.Transactions {
		tx := &journal.Transactions[i]

		// An assignment in a balance-checked group takes its amount from the
		// running balance of the whole journal, which this single-transaction
		// check cannot see. The lens makes no balance claim and offers no fix; the
		// journal-level diagnostics carry
		// the verdict.
		if analyzer.HasCheckedBalanceAssignment(tx) {
			lenses = append(lenses, protocol.CodeLens{
				Range:   astRangeToLSP(mapper, tx.Date.Range),
				Command: protocol.Command{Title: fmt.Sprintf("%d postings | balance assignment", len(tx.Postings))},
			})
			continue
		}

		result := analyzer.CheckBalanceFor(settings.Target, tx, decimal.NewFromFloat(settings.Diagnostics.BalanceTolerance))

		title := buildCodeLensTitle(result, len(tx.Postings))
		lens := protocol.CodeLens{
			Range:   astRangeToLSP(mapper, tx.Date.Range),
			Command: protocol.Command{Title: title},
		}
		if !result.Balanced {
			// Carry the document URI and the transaction range so
			// ExecuteCommand can re-resolve the exact transaction and apply the
			// balance quickfix via workspace/applyEdit.
			lens.Command.Command = "hledger.fixUnbalanced"
			arguments, err := commandArguments(string(params.TextDocument.URI), astRangeToLSP(mapper, tx.Range))
			if err != nil {
				return nil, fmt.Errorf("marshal code lens arguments: %w", err)
			}
			lens.Command.Arguments = arguments
		}
		lenses = append(lenses, lens)
	}

	return lenses, nil
}

func (s *Server) CodeLensResolve(_ context.Context, params *protocol.CodeLens) (*protocol.CodeLens, error) {
	return params, nil
}

func buildCodeLensTitle(result *analyzer.BalanceResult, postingCount int) string {
	if result.Balanced {
		return fmt.Sprintf("\u2713 balanced | %d postings", postingCount)
	}

	if len(result.Differences) == 0 {
		// More than one posting has no amount, so there is no residual to show.
		// The lens stays informative instead of rendering an empty list.
		return fmt.Sprintf("\u2717 unbalanced | %d postings", postingCount)
	}

	commodities := make([]string, 0, len(result.Differences))
	for c := range result.Differences {
		commodities = append(commodities, c)
	}
	sort.Strings(commodities)

	var diffs []string
	for _, c := range commodities {
		diffs = append(diffs, fmt.Sprintf("%s off by %s", c, result.Differences[c].String()))
	}

	return fmt.Sprintf("\u2717 unbalanced: %s", strings.Join(diffs, ", "))
}
