package rules

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/target"
)

func TestParseForTarget_MergeDirectives(t *testing.T) {
	input := "merge 2\nif %type CONVERT\n    merge\n    account2 assets:bank\n"
	rf, diags := ParseForTarget(input, target.V2)
	require.Empty(t, diags)
	require.Len(t, rf.Merges, 1)
	assert.Equal(t, 2, rf.Merges[0].Count)
	require.Len(t, rf.IfBlocks, 1)
	require.Len(t, rf.IfBlocks[0].Merges, 1)
	assert.Equal(t, 1, rf.IfBlocks[0].Merges[0].Count)

	one, _ := ParseForTarget("merge\n", target.V1)
	assert.Empty(t, one.Merges)
	_, diags = ParseForTarget("merge\n", target.V1)
	assert.NotEmpty(t, diags)
}

func TestDiagnostics_Target2SourceRules(t *testing.T) {
	rf, _ := ParseForTarget("source a.csv\nsource b.csv\nfields date\nfields amount\n", target.V2)
	diags := Diagnostics(rf, nil)
	codes := make([]string, 0, len(diags))
	for _, d := range diags {
		codes = append(codes, d.Code)
	}
	assert.Contains(t, codes, "DUPLICATE_SOURCE")
	assert.NotContains(t, codes, "DUPLICATE_FIELDS", "repeated settings follow last-wins in hledger 2")
}

func TestCompleteForTarget_MergeIsHledger2Only(t *testing.T) {
	hasMerge := func(version target.Target) bool {
		for _, item := range CompleteForTarget("", 0, 0, nil, nil, version) {
			if item.Label == "merge" {
				return true
			}
		}
		return false
	}
	assert.False(t, hasMerge(target.V1))
	assert.True(t, hasMerge(target.V2))
}
