package analyzer

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/ast"
	"github.com/juev/hledger-lsp/internal/include"
	"github.com/juev/hledger-lsp/internal/parser"
	"github.com/juev/hledger-lsp/internal/target"
)

func resolvedForTypes(t *testing.T, sources ...string) *include.ResolvedJournal {
	t.Helper()
	resolved := &include.ResolvedJournal{Primary: nil}
	for index, content := range sources {
		parsed, errs := parser.ParseWithContext(content, parser.NewContext(target.V2), nil)
		require.Empty(t, errs)
		if index == 0 {
			resolved.Primary = parsed.Journal
			continue
		}
		if resolved.Files == nil {
			resolved.Files = make(map[string]*ast.Journal)
		}
		path := "included.journal"
		resolved.Files[path] = parsed.Journal
		resolved.FileOrder = append(resolved.FileOrder, path)
	}
	return resolved
}

func TestAccountTypes_DeclaredInheritedAndInferred(t *testing.T) {
	resolved := resolvedForTypes(t, `account assets  ; type: L
account actifs  ; type: A
account revenues:gain  ; type: G
account revenues:other
`,
	)
	types := NewAccountTypes(resolved)
	assert.Equal(t, AccountTypeLiability, types.Type("assets"))
	assert.Equal(t, AccountTypeLiability, types.Type("assets:broker"))
	assert.Equal(t, AccountTypeAsset, types.Type("actifs:actions"))
	assert.Equal(t, AccountTypeCash, types.Type("cash"))
	assert.Equal(t, AccountTypeGain, types.Type("revenues:gain"))
	assert.Equal(t, AccountTypeEquity, types.Type("equity"))
	assert.Equal(t, AccountTypeUnrealisedGain, types.Type("equity:unrealised-gain"))
	assert.Equal(t, AccountTypeExpense, types.Type("expenses:food"))
	assert.Equal(t, AccountTypeUnknown, types.Type("other:thing"))
	assert.Equal(t, LotDirectionLong, types.LotDirection("actifs:actions"))
	assert.Equal(t, LotDirectionShort, types.LotDirection("liabilities:card"))
}

func TestAccountTypes_GainAccountSelection(t *testing.T) {
	resolved := resolvedForTypes(t, `account revenues:first  ; type: G
account revenues:second  ; type: G
account income:capital-gains
`,
	)
	types := NewAccountTypes(resolved)
	assert.Equal(t, "revenues:first", types.GainAccount([]string{"revenues:second", "income:capital-gains"}))

	empty := NewAccountTypes(&include.ResolvedJournal{})
	assert.Equal(t, "revenues:gain", empty.GainAccount(nil))
	assert.Equal(t, "income:capital-gains", empty.GainAccount([]string{"income:capital-gains", "revenues:gain"}))
}

func TestDirectivesWithSource_PreservesPathOrder(t *testing.T) {
	primary, errs := parser.ParseWithContext("account a\ninclude child.journal\n", parser.NewContext(target.V2), nil)
	require.Empty(t, errs)
	child, errs := parser.ParseWithContext("account b\n", parser.NewContext(target.V2), nil)
	require.Empty(t, errs)
	resolved := &include.ResolvedJournal{
		Occurrences: []include.JournalOccurrence{
			{ID: 1, Path: "/main.journal", Journal: primary.Journal},
			{ID: 2, Path: "/child.journal", Journal: child.Journal},
		},
		Items: []include.ResolvedItem{
			{OccurrenceID: 1, Kind: include.ResolvedItemDirective, Index: 0},
			{OccurrenceID: 2, Kind: include.ResolvedItemDirective, Index: 0},
		},
	}
	directives := resolved.DirectivesWithSource()
	require.Len(t, directives, 2)
	assert.Equal(t, "/main.journal", directives[0].Path)
	assert.Equal(t, "/child.journal", directives[1].Path)
	assert.Equal(t, "a", directives[0].Directive.(ast.AccountDirective).Account.Name)
	assert.Equal(t, "b", directives[1].Directive.(ast.AccountDirective).Account.Name)
}
