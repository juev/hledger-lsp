package analyzer

import (
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/include"
	"github.com/juev/hledger-lsp/internal/parser"
	"github.com/juev/hledger-lsp/internal/target"
)

func analyzeTarget2(t *testing.T, input string) *AnalysisResult {
	t.Helper()
	parsed, errs := parser.ParseWithContext(input, parser.NewContext(target.V2), nil)
	require.Empty(t, errs)
	a := New()
	a.SetTarget(target.V2)
	return a.Analyze(parsed.Journal)
}

func resolvedFromSourcesV2(t *testing.T, sources ...journalSource) *include.ResolvedJournal {
	t.Helper()
	return resolvedFromSourcesWithDirectives(t, target.V2, sources...)
}

func resolvedFromSourcesWithDirectives(t *testing.T, version target.Target, sources ...journalSource) *include.ResolvedJournal {
	t.Helper()
	resolved := &include.ResolvedJournal{}
	for i, source := range sources {
		parsed, errs := parser.ParseWithContext(source.content, parser.NewContext(version), nil)
		require.Empty(t, errs, "source %s", source.path)
		id := include.OccurrenceID(i + 1)
		resolved.Occurrences = append(resolved.Occurrences, include.JournalOccurrence{
			ID:      id,
			Path:    source.path,
			Journal: parsed.Journal,
		})
		for index := range parsed.Journal.Directives {
			resolved.Items = append(resolved.Items, include.ResolvedItem{
				OccurrenceID: id,
				Kind:         include.ResolvedItemDirective,
				Index:        index,
			})
		}
		for index := range parsed.Journal.Transactions {
			resolved.Items = append(resolved.Items, include.ResolvedItem{
				OccurrenceID: id,
				Kind:         include.ResolvedItemTransaction,
				Index:        index,
			})
		}
	}
	if len(resolved.Occurrences) > 0 {
		resolved.Primary = resolved.Occurrences[0].Journal
	}
	return resolved
}

func TestAnalyzer_RoundedSplitSuggestsLeavingAnAmountBlank(t *testing.T) {
	result := analyzeTarget2(t, `2026-01-01
    assets          $-100
    expenses:dining  ($100/3)
    expenses:receivable:a  ($100/3)
    expenses:receivable:b  ($100/3)
`)

	require.Len(t, result.Diagnostics, 1)
	assert.Equal(t, "UNBALANCED", result.Diagnostics[0].Code)
	assert.Contains(t, result.Diagnostics[0].Message, "Note, amounts calculated with * or / are rounded; to split unevenly, leave one amount blank.")
}

func TestAnalyzer_RoundedBalancedVirtualPostingsSuggestLeavingAnAmountBlank(t *testing.T) {
	result := analyzeTarget2(t, `2026-01-01
    a      $1
    b      $-1
    [c]    $10 / 4
    [d]    $-3
`)

	require.Len(t, result.Diagnostics, 1)
	assert.Equal(t, "UNBALANCED", result.Diagnostics[0].Code)
	assert.Contains(t, result.Diagnostics[0].Message, "calculated with * or / are rounded")
}

func TestAnalyzer_NoRoundingHintWhenTheResultDidNotChange(t *testing.T) {
	result := analyzeTarget2(t, `2026-01-01
    a    $10.00 * 0.15
    b    $-1.49
`)

	require.Len(t, result.Diagnostics, 1)
	assert.Equal(t, "UNBALANCED", result.Diagnostics[0].Code)
	assert.NotContains(t, result.Diagnostics[0].Message, "calculated with * or / are rounded")
}

func TestCheckJournalBalance_RoundedSplitSuggestsLeavingAnAmountBlank(t *testing.T) {
	resolved := resolvedFromSourcesV2(t, journalSource{path: "/main.journal", content: `2026-01-01
    assets          $-100
    expenses:dining  ($100/3)
    expenses:receivable:a  ($100/3)
    expenses:receivable:b  ($100/3)
`})

	diagnostics := CheckJournalBalance(resolved, decimal.Zero, JournalCheckOptions{Target: target.V2})
	require.Len(t, diagnostics, 1)
	assert.Equal(t, CodeUnbalanced, diagnostics[0].Code)
	assert.Contains(t, diagnostics[0].Message, "calculated with * or / are rounded")
}
