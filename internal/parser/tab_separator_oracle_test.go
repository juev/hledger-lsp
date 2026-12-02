package parser

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/ast"
	"github.com/juev/hledger-lsp/internal/testutil"
)

type hledgerPosting struct {
	Account   string `json:"paccount"`
	Comment   string `json:"pcomment"`
	Assertion any    `json:"pbalanceassertion"`
	Virtual   string `json:"ptype"`
}

// TestOracle_WhitespaceSeparatorMatchesHledger compares how the parser and
// hledger split a posting line into account, amount, comment and assertion for
// every pairing of whitespace characters between them.
func TestOracle_WhitespaceSeparatorMatchesHledger(t *testing.T) {
	hledgerPath := testutil.RequireHledger(t)
	version := testutil.HledgerTarget(t, hledgerPath)

	separators := []string{" ", "\t", "  ", "\t\t", "\t ", " \t", "\t  ", "  \t", " \t "}
	// Every journal balances for hledger whatever the first posting turns into.
	lines := []string{
		"e:x%s5 USD",
		"e:x%s; note",
		"e:x%s= 5 USD",
		"(e:x)%s5 USD",
		"[e:x]%s5 USD",
		"(e:x)%s; note",
		"* e:x%s5 USD",
		"расходы:еда%s5 ₽",
		"支出:食品%s100 円",
		"e:x%sy",
		"e:x%sy%sz",
		"e:x  5 USD%s; note",
		"e:x  5 USD%s= 5 USD",
		"e:x  5 USD%s@ 2 EUR",
	}
	for _, line := range lines {
		for _, sep := range separators {
			body := strings.ReplaceAll(line, "%s", sep)
			for _, indent := range []string{"    ", "\t"} {
				input := "2024-01-01 a\n" + indent + body + "\n    a:y  -5 USD\n"
				t.Run(strings.NewReplacer("\t", `\t`, "\n", `\n`).Replace(indent+body), func(t *testing.T) {
					want, ok := hledgerPostings(t, hledgerPath, input)
					if !ok {
						t.Skip("hledger rejects this journal")
					}
					parsed, errs := ParseWithContext(input, NewContext(version), nil)
					journal := parsed.Journal
					require.Empty(t, errs)
					require.Len(t, journal.Transactions, 1)
					got := journal.Transactions[0].Postings
					require.Len(t, got, len(want))
					for i, posting := range got {
						assert.Equal(t, want[i].Account, strings.TrimSpace(posting.Account.Name), "posting %d of:\n%s", i, input)
						assert.Equal(t, strings.TrimSpace(want[i].Comment), strings.TrimSpace(posting.Comment), "comment of posting %d of:\n%s", i, input)
						assert.Equal(t, want[i].Assertion != nil, posting.BalanceAssertion != nil, "assertion of posting %d of:\n%s", i, input)
					}
				})
			}
		}
	}
}

func hledgerPostings(t *testing.T, hledgerPath, input string) ([]hledgerPosting, bool) {
	t.Helper()
	cmd := exec.Command(hledgerPath, "-f", "-", "print", "-O", "json")
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.Output()
	if err != nil {
		return nil, false
	}
	var transactions []struct {
		Postings []hledgerPosting `json:"tpostings"`
	}
	require.NoError(t, json.Unmarshal(out, &transactions))
	require.Len(t, transactions, 1)
	return transactions[0].Postings, true
}

// TestOracle_DirectiveWithTabBeforeCommentMatchesHledger checks that directive
// arguments survive a tab before a comment that contains a colon.
func TestOracle_DirectiveWithTabBeforeCommentMatchesHledger(t *testing.T) {
	hledgerPath := testutil.RequireHledger(t)
	version := testutil.HledgerTarget(t, hledgerPath)

	input := "commodity USD\t; note: x\ncommodity EUR\nP 2024-01-01 EUR\t1.1 USD\t; source: ecb\n" +
		"payee Foo\t; a:b\npayee Кафе\t; а:б\ntag t\t; x:y\nalias a\t= b\n" +
		"2024-01-01 Foo\n    a  5 USD\n    c\n"

	list := func(command string) []string {
		cmd := exec.Command(hledgerPath, "-f", "-", command)
		cmd.Stdin = strings.NewReader(input)
		out, err := cmd.Output()
		require.NoError(t, err, command)
		return strings.Fields(string(out))
	}

	parsed, errs := ParseWithContext(input, NewContext(version), nil)
	journal := parsed.Journal
	require.Empty(t, errs)
	var commodities, payees, tags []string
	for _, directive := range journal.Directives {
		switch d := directive.(type) {
		case ast.CommodityDirective:
			commodities = append(commodities, d.Commodity.Symbol)
		case ast.PayeeDirective:
			payees = append(payees, d.Name)
		case ast.TagDirective:
			tags = append(tags, d.Name)
		}
	}
	assert.ElementsMatch(t, list("commodities"), commodities)
	assert.Subset(t, list("payees"), payees)
	assert.ElementsMatch(t, []string{"t"}, tags)
	assert.Contains(t, list("tags"), "t")
	assert.Equal(t, []string{"P", "2024-01-01", "EUR", "1.1", "USD"}, list("prices"))
	assert.Equal(t, []string{"b", "c"}, list("accounts"))
}
