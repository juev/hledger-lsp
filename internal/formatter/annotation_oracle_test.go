package formatter

import (
	"strings"
	"testing"

	"github.com/juev/hledger-lsp/internal/target"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/parser"
	"github.com/juev/hledger-lsp/internal/testutil"
	"github.com/juev/hledger-lsp/internal/textutil"
)

// acceptedAnnotations are posting amounts hledger accepts: costs, lot costs,
// lot dates and notes, and balance assertions, with quoted commodities that
// contain spaces in either position and in non-ASCII scripts.
var acceptedAnnotations = []string{
	`1 Q {{"A B" -5}}`,
	`1 Q {"A B" -5}`,
	`1 Q {-5 "A B"}`,
	`1 Q {{-5 "A B"}}`,
	`1 Q {-"A B" 5}`,
	`1 Q {=  "A B" 5}`,
	`1 Q {{=5 "A B"}}`,
	`"X Y" 1 {"A B" 5}`,
	`"Ж Ы" 1 {"П Р" 5}`,
	`1 "漢 字" {{5 "漢 字"}}`,
	`1 Q {"漢 字" 5} [2024-01-01] (заметка)`,
	`1 Q @ "A B" 5`,
	`1 Q @@ 5 "A B"`,
	`"X Y" 1 @ -"A B" 5`,
	`1 Q @ 5 "漢 字"`,
	`1 Q {"A B" 5} [2024-01-01] (n)`,
	`1 Q (note) [2024-01-01] {{5 "A B"}} @ "C D" 2`,
	`1 Q @ 3 "C D" {"A B" 5}`,
	`"A B" 1 = "A B" 1`,
	`1 "A B" = 1 "A B"`,
	`1 Q = 1 Q @ "A B" 5`,
	`1 Q {}`,
	`1 Q {{}}`,
	`1 Q {=}`,
	`1 Q ()`,
	`1 Q @ 3 Y(n)`,
	`1 Q @ 3 Y(n) [2024-01-01]`,
	`1 Q(n)`,
	`1 Q {5 X}(n)`,
	`1 "A B"(n)`,
	`1 Q (n)[2024-01-01]`,
	`$1[2024-01-01]`,
	`1 "Q"[2024-01-01]`,
	`1 "A B"[2024-01-01]`,
	`EUR 1[2024-01-01]`,
	`€1[2024-01-01]`,
	`$-1[2024-01-01]`,
	`-$1[2024-01-01]`,
	`1 Q @ $3[2024-01-01]`,
	`1 Q @ 3 "Y"[2024-01-01]`,
	`1 Q(a,b)`,
	`1 Q(a)(b)`,
	`1 Q {5 X}[2024-01-01](n)`,
	`"Ж Ы" 1 = "Ж Ы" 1`,
	`1 "漢 字" = 1 "漢 字" @@ 5 "Ж Ы"`,
}

// rejectedAnnotations are amounts hledger 1.52.4 refuses to read.
var rejectedAnnotations = []string{
	`1 Q @ -5 X @ 5 Y`,
	`1 Q @ 5 X @@ 6 X`,
	`1 Q {{-5;c}}`,
	`1 Q {5 X} {6 Y}`,
	`1 Q [2024-01-01] [2024-01-02]`,
	`1 Q (a) {5 X} (b)`,
	`1 Q {5 X`,
	`1 Q {{5 X}`,
	`1 Q {5 X}}`,
	`1 Q {5 X} @`,
	`1 Q @ (n)`,
	`1 Q {"lbl", 5 X}`,
	`1 Q {"lbl",5 X}`,
	`1 Q {2026-01-15, 5 X}`,
	`1 Q {2026-01-15, "lbl", 5 X}`,
	`1 Q {"A;B" 5}`,
	`1 "A;B"`,
	`1 Q = 1 Q {5 X}`,
	`1 Q = 1 Q [2024-01-01]`,
	`1 Q = 1 Q (n)`,
	`1 Q = 1 Q {5 X} @ 3 Y`,
	`$`,
	`1 Q []`,
	`1 Q(n)[2024-01-01]`,
	`1 Q(a b)`,
	`1 Q(1)`,
	`1 Q[2024-01-01]`,
	`1 €[2024-01-01]`,
	`1[2024-01-01]`,
	`1 Q @ 3 Y[2024-01-01]`,
	`1 Q (n`,
	`1 Q [2024-01-01`,
	`1 Q {5 X} (n`,
	`{5 X}`,
	`@ 5 X`,
	`[2024-01-01]`,
	`(n)`,
	`{"A B"`,
	`1 Q {$`,
	`1 Q {X`,
	`1 Q {-`,
}

func annotationJournal(amount string) string {
	return "2024-01-01 x\n    a  " + amount + "\n    b\n"
}

func TestOracle_FormattingKeepsAnnotationMeaning(t *testing.T) {
	hledgerPath := testutil.RequireHledger(t)
	version := testutil.HledgerTarget(t, hledgerPath)
	var flags []string
	if version == target.V2 {
		// Compare amount syntax and meaning independently of lot inventory checks.
		flags = []string{"--ignore-lots"}
	}
	for _, amounts := range [][]string{acceptedAnnotations, rejectedAnnotations} {
		for _, amount := range amounts {
			t.Run(amount, func(t *testing.T) {
				input := annotationJournal(amount)
				before, ok := testutil.HledgerMeaning(t, hledgerPath, input, flags...)
				parsed, errs := parser.ParseWithContext(input, parser.NewContext(version), nil)
				journal := parsed.Journal
				require.Equal(t, ok, len(errs) == 0, "parser errors: %v", errs)
				if !ok {
					return
				}
				once := applyEdits(input, FormatDocument(journal, input))
				after, ok := testutil.HledgerMeaning(t, hledgerPath, once, flags...)
				require.True(t, ok, "formatted journal rejected:\n%s", once)
				assert.Equal(t, before, after, "formatted journal:\n%s", once)
				assert.Equal(t, once, formatForTargetOracle(t, version, once), "format(format(x)) must equal format(x)")
			})
		}
	}
}

func TestFormatDocument_AnnotationsKeepTheirQuotedCommodity(t *testing.T) {
	cases := map[string]string{
		`1 Q {{"A B" -5}}`:                 `1 Q {{"A B" -5}}`,
		`1 Q {"A B" -5}`:                   `1 Q {"A B" -5}`,
		`1 Q {-5 "A B"}`:                   `1 Q {-5 "A B"}`,
		`1 Q {=  "A B" 5}`:                 `1 Q {="A B" 5}`,
		`"Ж Ы" 1 {"П Р" 5}`:                `"Ж Ы" 1 {"П Р" 5}`,
		`1 "漢 字" {{5 "漢 字"}}`:              `1 "漢 字" {{5 "漢 字"}}`,
		`1 Q @ "A B" 5`:                    `1 Q @ "A B" 5`,
		`1 Q (n) [2024-01-01] {{5 "A B"}}`: `1 Q {{5 "A B"}} [2024-01-01] (n)`,
		`1 Q = 1 Q @@ 5 "漢 字"`:             `1 Q = 1 Q @@ 5 "漢 字"`,
		`1 Q {}`:                           `1 Q {}`,
		`1 Q {{}}`:                         `1 Q {{}}`,
		`1 Q {=}`:                          `1 Q {}`,
		`1 Q ()`:                           `1 Q ()`,
		`1 Q @ 3 Y(n)`:                     `1 Q @ 3 Y(n)`,
		`1 Q {5 X}(n)`:                     `1 Q {5 X} (n)`,
	}

	for amount, want := range cases {
		t.Run(amount, func(t *testing.T) {
			input := annotationJournal(amount)
			once := formatForOracle(t, input)
			assert.Equal(t, "2024-01-01 x\n    a  "+want+"\n    b\n", once)
			assert.Equal(t, once, formatForOracle(t, once), "formatting must be idempotent")

			crlf := strings.ReplaceAll(input, "\n", "\r\n")
			assert.Equal(t, once, formatForOracle(t, textutil.NormalizeLineEndings(crlf)))
		})
	}
}

func TestFormatDocument_RejectedAnnotationLinesAreLeftAlone(t *testing.T) {
	for _, amount := range rejectedAnnotations {
		t.Run(amount, func(t *testing.T) {
			input := "2024-01-01 x\n    a   " + amount + "\n    b\n"
			journal, errs := parser.Parse(input)
			require.NotEmpty(t, errs)
			assert.Equal(t, input, applyEdits(input, FormatDocument(journal, input)))
		})
	}
}
