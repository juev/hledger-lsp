package analyzer

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/juev/hledger-lsp/internal/testutil"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/parser"
)

// headerDateTagCases are date:/date2: tags in the comment of a transaction and
// of its postings. hledger 1.52.4 reads a posting date only from the comment of
// a posting and the ; lines below it: in the header comment and on the comment
// lines before the first posting the tag is prose, so any value loads there.
// want holds the date tag diagnostic each journal must produce, nil if none.
var headerDateTagCases = []struct {
	name  string
	input string
	want  *dateTagDiagnostic
}{
	{name: "header, yearless month 13", input: "2023-01-01 t  ; date:13-05\n    a  5 USD\n    b\n"},
	{name: "header, month 13", input: "2023-01-01 t  ; date:2024-13-05\n    a  5 USD\n    b\n"},
	{name: "header, not a date", input: "2023-01-01 t  ; date:garbage\n    a  5 USD\n    b\n"},
	{name: "header, empty value", input: "2023-01-01 t  ; date:\n    a  5 USD\n    b\n"},
	{name: "header, secondary month 13", input: "2023-01-01 t  ; date2:2024-13-05\n    a  5 USD\n    b\n"},
	{name: "header, Cyrillic and CJK prose", input: "2023-01-01 касса  ; заметка date:2024-13-05 日本\n    現金  5 USD\n    капитал\n"},
	{name: "header continuation, month 13", input: "2023-01-01 t\n    ; date:2024-13-05\n    a  5 USD\n    b\n"},
	{name: "header continuation, empty value", input: "2023-01-01 t\n    ; date:\n    a  5 USD\n    b\n"},
	{name: "header continuation, secondary not a date", input: "2023-01-01 t  ; note\n    ; date2:garbage\n    a  5 USD\n    b\n"},

	{
		name:  "posting, month 13",
		input: "2023-01-01 t\n    a  5 USD  ; date:2024-13-05\n    b\n",
		want:  &dateTagDiagnostic{"INVALID_DATE_TAG", 2, 17},
	},
	{
		name:  "posting, yearless month 13",
		input: "2023-01-01 t\n    a  5 USD  ; date:13-05\n    b\n",
		want:  &dateTagDiagnostic{"INVALID_DATE_TAG", 2, 17},
	},
	{
		name:  "posting continuation, month 13",
		input: "2023-01-01 t\n    a  5 USD\n    ; date:2024-13-05\n    b\n",
		want:  &dateTagDiagnostic{"INVALID_DATE_TAG", 3, 7},
	},
	{
		name:  "posting continuation, yearless month 13",
		input: "2023-01-01 t\n    a  5 USD\n    ; date:13-05\n    b\n",
		want:  &dateTagDiagnostic{"INVALID_DATE_TAG", 3, 7},
	},
	{
		name:  "posting continuation, empty value",
		input: "2023-01-01 t\n    a  5 USD\n    ; date:\n    b\n",
		want:  &dateTagDiagnostic{"EMPTY_DATE_TAG", 3, 7},
	},
	{
		name:  "header and posting, only the posting is refused",
		input: "2023-01-01 t  ; date:2024-13-05\n    ; date2:garbage\n    a  5 USD  ; date2:2024-13-05\n    b\n",
		want:  &dateTagDiagnostic{"INVALID_DATE_TAG", 3, 17},
	},
}

type dateTagDiagnostic struct {
	code         string
	line, column int
}

func dateTagDiagnostics(diagnostics []Diagnostic) []dateTagDiagnostic {
	var got []dateTagDiagnostic
	for _, d := range diagnostics {
		if d.Code == "INVALID_DATE_TAG" || d.Code == "EMPTY_DATE_TAG" {
			got = append(got, dateTagDiagnostic{d.Code, d.Range.Start.Line, d.Range.Start.Column})
		}
	}
	return got
}

func TestAnalyzer_HeaderDateTagsAreProse(t *testing.T) {
	for _, tc := range headerDateTagCases {
		t.Run(tc.name, func(t *testing.T) {
			journal, errs := parser.Parse(tc.input)
			require.Empty(t, errs)

			var want []dateTagDiagnostic
			if tc.want != nil {
				want = []dateTagDiagnostic{*tc.want}
			}
			assert.Equal(t, want, dateTagDiagnostics(New().Analyze(journal).Diagnostics))
		})
	}
}

func TestOracle_HeaderDateTagVerdictsMatchHledger(t *testing.T) {
	hledgerPath := testutil.RequireHledger(t)
	version := testutil.HledgerTarget(t, hledgerPath)

	for _, tc := range headerDateTagCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, hledgerPath, "-f", "-", "check")
			cmd.Stdin = strings.NewReader(tc.input)
			output, err := cmd.CombinedOutput()
			require.NoError(t, ctx.Err(), "hledger did not finish")

			parsed, errs := parser.ParseWithContext(tc.input, parser.NewContext(version), nil)
			require.Empty(t, errs)
			analyzer := New()
			analyzer.SetTarget(version)
			diagnostics := dateTagDiagnostics(analyzer.Analyze(parsed.Journal).Diagnostics)
			if err == nil {
				assert.Empty(t, diagnostics, "hledger loads:\n%s", tc.input)
				return
			}
			require.Len(t, diagnostics, 1, "%s", output)
			assert.Contains(t, string(output), "-:"+strconv.Itoa(diagnostics[0].line)+":", "hledger must point at the same line")
		})
	}
}
