package rules

import (
	"fmt"
	"strings"

	"github.com/juev/hledger-lsp/internal/ast"
	hledgerparser "github.com/juev/hledger-lsp/internal/parser"
	"github.com/juev/hledger-lsp/internal/target"
)

// DiagnosticSeverity mirrors LSP diagnostic severity levels.
type DiagnosticSeverity int

const (
	SeverityError   DiagnosticSeverity = 1
	SeverityWarning DiagnosticSeverity = 2
)

// Diagnostic represents a single rules-file validation issue.
type Diagnostic struct {
	Range    ast.Range
	Message  string
	Code     string
	Severity DiagnosticSeverity
}

var validBalanceTypes = map[string]bool{
	"=": true, "==": true, "=*": true, "==*": true,
}

// Diagnostics returns validation diagnostics for a parsed rules file.
// parseDiags must be the diagnostics returned by Parse.
func Diagnostics(rf *RulesFile, parseDiags []Diagnostic) []Diagnostic {
	if rf == nil {
		return []Diagnostic{}
	}
	var diags []Diagnostic

	if rf.Target != target.V2 && len(rf.FieldsDefs) > 1 {
		for _, fd := range rf.FieldsDefs[1:] {
			diags = append(diags, Diagnostic{
				Range:    fd.Range,
				Message:  "duplicate 'fields' directive",
				Code:     "DUPLICATE_FIELDS",
				Severity: SeverityWarning,
			})
		}
	}

	if rf.Target == target.V2 && len(rf.Sources) > 1 {
		for _, source := range rf.Sources[1:] {
			diags = append(diags, Diagnostic{
				Range:    source.Range,
				Message:  "duplicate 'source' directive",
				Code:     "DUPLICATE_SOURCE",
				Severity: SeverityError,
			})
		}
	}

	for _, d := range rf.Directives {
		switch d.Name {
		case "decimal-mark":
			if d.Value != "." && d.Value != "," {
				diags = append(diags, Diagnostic{
					Range:    d.Range,
					Message:  "invalid decimal-mark: must be '.' or ','",
					Code:     "INVALID_DECIMAL_MARK",
					Severity: SeverityError,
				})
			}
		case "balance-type":
			if d.Value != "" && !validBalanceTypes[d.Value] {
				diags = append(diags, Diagnostic{
					Range:    d.Range,
					Message:  "invalid balance-type: must be one of =, ==, =*, ==*",
					Code:     "INVALID_BALANCE_TYPE",
					Severity: SeverityError,
				})
			}
		}
	}

	diags = append(diags, ruleValueDiagnostics(rf)...)
	if rf.Target == target.V2 {
		diags = append(diags, templateDiagnostics(rf)...)
	}

	diags = append(diags, parseDiags...)
	return diags
}

func ruleValueDiagnostics(rf *RulesFile) []Diagnostic {
	decimalMark := effectiveDecimalMark(rf)
	assignments := append([]FieldAssignment(nil), rf.Assignments...)
	for _, block := range rf.IfBlocks {
		assignments = append(assignments, block.Assignments...)
	}

	var diags []Diagnostic
	for _, assignment := range assignments {
		value := strings.TrimSpace(assignment.Value)
		if value == "" || strings.Contains(value, "%") {
			// A CSV template's type is unknown until a record is read. Leave it
			// to the binary rather than guessing and producing a false error.
			continue
		}
		switch {
		case isAmountField(assignment.Field):
			if err := hledgerparser.ValidateAmount(value, hledgerparser.AmountValidation{Target: rf.Target, DecimalMark: decimalMark}); err != nil {
				diags = append(diags, valueDiagnostic(assignment, "INVALID_AMOUNT_VALUE", "invalid amount value: "+err.Error()))
			}
		case isCurrencyField(assignment.Field):
			if err := validateCurrencyValue(value, rf.Target, decimalMark); err != nil {
				diags = append(diags, valueDiagnostic(assignment, "INVALID_CURRENCY_VALUE", "invalid currency value: "+err.Error()))
			}
		}
	}
	return diags
}

func valueDiagnostic(assignment FieldAssignment, code, message string) Diagnostic {
	rng := assignment.ValueRange
	if rng.Start == (ast.Position{}) {
		rng = assignment.Range
	}
	return Diagnostic{Range: rng, Message: message, Code: code, Severity: SeverityError}
}

func isAmountField(field string) bool {
	if field == "amount" || field == "amount-in" || field == "amount-out" {
		return true
	}
	if !strings.HasPrefix(field, "amount") {
		return false
	}
	rest := field[len("amount"):]
	digits := 0
	for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
		digits++
	}
	return digits > 0 && (digits == len(rest) || rest[digits:] == "-in" || rest[digits:] == "-out")
}

func isCurrencyField(field string) bool {
	if field == "currency" {
		return true
	}
	if !strings.HasPrefix(field, "currency") {
		return false
	}
	rest := field[len("currency"):]
	if rest == "" {
		return false
	}
	for _, r := range rest {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func validateCurrencyValue(value string, t target.Target, decimalMark string) error {
	if strings.HasPrefix(value, `"`) && strings.HasSuffix(value, `"`) && len(value) >= 2 {
		return nil
	}
	hasSpace := strings.IndexFunc(value, func(r rune) bool { return r == ' ' || r == '\t' }) >= 0
	if t != target.V2 {
		if hasSpace {
			return fmt.Errorf("%q is not a commodity symbol", value)
		}
		return nil
	}
	if err := hledgerparser.ValidateAmount(value, hledgerparser.AmountValidation{Target: t, DecimalMark: decimalMark}); err == nil {
		return nil
	}
	if !hasSpace {
		return nil
	}
	return fmt.Errorf("%q is neither a commodity symbol nor a dummy amount", value)
}

func effectiveDecimalMark(rf *RulesFile) string {
	if rf.Target == target.V2 {
		for i := len(rf.Directives) - 1; i >= 0; i-- {
			if rf.Directives[i].Name == "decimal-mark" {
				return rf.Directives[i].Value
			}
		}
		return ""
	}
	for _, directive := range rf.Directives {
		if directive.Name == "decimal-mark" {
			return directive.Value
		}
	}
	return ""
}

func templateDiagnostics(rf *RulesFile) []Diagnostic {
	declared := effectiveFieldNames(rf)
	assignments := append([]FieldAssignment(nil), rf.Assignments...)
	for _, block := range rf.IfBlocks {
		assignments = append(assignments, block.Assignments...)
	}

	var diags []Diagnostic
	for _, assignment := range assignments {
		scan := scanTemplateValue(assignment.Value, declared)
		for _, issue := range scan.Issues {
			diags = append(diags, Diagnostic{
				Range:    templateIssueRange(assignment, issue),
				Message:  issue.Message,
				Code:     issue.Code,
				Severity: SeverityError,
			})
		}
	}
	if message, rng, ok := templateDependencyIssue(assignments); ok {
		diags = append(diags, Diagnostic{
			Range:    rng,
			Message:  message,
			Code:     "TEMPLATE_FIELD_LOOP",
			Severity: SeverityError,
		})
	}
	for _, block := range rf.IfBlocks {
		if len(block.Merges) == 0 {
			continue
		}
		for _, pattern := range block.Patterns {
			scan := scanTemplateValue(pattern, declared)
			for _, ref := range scan.Refs {
				if ref.Row >= 2 {
					diags = append(diags, Diagnostic{
						Range:    block.Range,
						Message:  "an if block containing a merge rule matches on a later row's field (" + pattern[ref.Start:ref.End] + "); this can not trigger a merge",
						Code:     "MERGE_LATER_ROW_MATCHER",
						Severity: SeverityWarning,
					})
					break
				}
			}
		}
	}
	return diags
}

func templateIssueRange(assignment FieldAssignment, issue templateIssue) ast.Range {
	base := assignment.ValueRange
	if base.Start == (ast.Position{}) {
		base = assignment.Range
	}
	start := base.Start
	start.Column += issue.Start
	start.Offset += issue.Start
	end := start
	if issue.End > issue.Start {
		end.Column += issue.End - issue.Start
		end.Offset += issue.End - issue.Start
	}
	return ast.Range{Start: start, End: end}
}
