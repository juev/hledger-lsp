package rules

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/juev/hledger-lsp/internal/ast"
)

// TemplateFunction describes one value function accepted inside %{...}.
type TemplateFunction struct {
	Name    string
	MinArgs int
	MaxArgs int
	Detail  string
}

// TemplateFunctions is the authoritative function list for validation and
// completion. MaxArgs < 0 means unbounded.
var TemplateFunctions = []TemplateFunction{
	{Name: "upper", MinArgs: 1, MaxArgs: 1, Detail: "uppercase text"},
	{Name: "lower", MinArgs: 1, MaxArgs: 1, Detail: "lowercase text"},
	{Name: "capitalize", MinArgs: 1, MaxArgs: 1, Detail: "capitalize each word"},
	{Name: "capitalise", MinArgs: 1, MaxArgs: 1, Detail: "capitalize each word"},
	{Name: "trim", MinArgs: 1, MaxArgs: 1, Detail: "trim surrounding spaces"},
	{Name: "negate", MinArgs: 1, MaxArgs: 1, Detail: "negate an amount"},
	{Name: "abs", MinArgs: 1, MaxArgs: 1, Detail: "absolute amount"},
	{Name: "concat", MinArgs: 1, MaxArgs: -1, Detail: "concatenate text"},
	{Name: "default", MinArgs: 1, MaxArgs: -1, Detail: "first non-empty value"},
	{Name: "join", MinArgs: 2, MaxArgs: -1, Detail: "join non-empty values"},
	{Name: "replace", MinArgs: 3, MaxArgs: 3, Detail: "replace a regular expression"},
	{Name: "substr", MinArgs: 2, MaxArgs: 3, Detail: "text substring"},
}

var templateFunctionsByName = func() map[string]TemplateFunction {
	functions := make(map[string]TemplateFunction, len(TemplateFunctions))
	for _, function := range TemplateFunctions {
		functions[function.Name] = function
	}
	return functions
}()

type templateRef struct {
	Name  string
	Row   int
	Start int
	End   int
}

type templateIssue struct {
	Message string
	Code    string
	Start   int
	End     int
}

type templateExprKind uint8

const (
	templateExprText templateExprKind = iota
	templateExprCSVField
	templateExprHledgerField
	templateExprFunction
)

type templateExpr struct {
	Kind  templateExprKind
	Name  string
	Start int
	End   int
	Args  []templateExpr
}

type templateScan struct {
	Refs    []templateRef
	Hledger []string
	Issues  []templateIssue
}

// scanTemplateValue finds field references and validates %{...} expressions.
// Positions are byte offsets into value.
func scanTemplateValue(value string, declared []string) templateScan {
	declaredNames := make(map[string]bool, len(declared))
	for _, name := range declared {
		declaredNames[name] = true
	}

	var scan templateScan
	for i := 0; i < len(value); {
		if value[i] != '%' || i+1 >= len(value) {
			i++
			continue
		}
		switch value[i+1] {
		case '{':
			end := matchingTemplateBrace(value, i+2)
			if end < 0 {
				scan.Issues = append(scan.Issues, templateIssue{
					Message: "unterminated %{...} expression",
					Code:    "TEMPLATE_SYNTAX",
					Start:   i,
					End:     len(value),
				})
				return scan
			}
			expression, issues := parseTemplateExpression(value[i+2:end], i+2)
			scan.Issues = append(scan.Issues, issues...)
			if expression != nil {
				validateTemplateExpression(*expression, declaredNames, &scan)
			}
			i = end + 1
		case '(':
			close := strings.IndexByte(value[i+2:], ')')
			if close < 0 {
				scan.Issues = append(scan.Issues, templateIssue{
					Message: "unterminated %(FIELD) reference",
					Code:    "TEMPLATE_SYNTAX",
					Start:   i,
					End:     len(value),
				})
				return scan
			}
			end := i + 2 + close
			name := value[i+2 : end]
			if name != "" {
				scan.Refs = append(scan.Refs, resolveTemplateRef(name, i, end+1, declaredNames))
			}
			i = end + 1
		default:
			nameEnd := templateIdentifierEnd(value, i+1)
			if nameEnd == i+1 {
				i++
				continue
			}
			scan.Refs = append(scan.Refs, resolveTemplateRef(value[i+1:nameEnd], i, nameEnd, declaredNames))
			i = nameEnd
		}
	}
	return scan
}

func resolveTemplateRef(name string, start, end int, declared map[string]bool) templateRef {
	ref := templateRef{Name: name, Row: 1, Start: start, End: end}
	if declared[name] {
		return ref
	}
	for split := strings.LastIndexByte(name, '_'); split > 0; split = strings.LastIndexByte(name[:split], '_') {
		rowText := name[split+1:]
		if rowText == "" || rowText[0] == '0' {
			continue
		}
		row := 0
		valid := true
		for _, r := range rowText {
			if r < '0' || r > '9' {
				valid = false
				break
			}
			row = row*10 + int(r-'0')
		}
		if valid && row >= 2 {
			ref.Name = name[:split]
			ref.Row = row
			break
		}
	}
	return ref
}

func templateIdentifierEnd(text string, start int) int {
	end := start
	for end < len(text) {
		r, size := utf8.DecodeRuneInString(text[end:])
		if !unicode.IsLetter(r) && !unicode.IsNumber(r) && r != '_' && r != '-' {
			break
		}
		end += size
	}
	return end
}

// matchingTemplateBrace returns the closing brace offset, ignoring braces in
// quoted strings.
func matchingTemplateBrace(text string, start int) int {
	depth := 1
	quoted := false
	escaped := false
	for i := start; i < len(text); i++ {
		c := text[i]
		if escaped {
			escaped = false
			continue
		}
		if quoted && c == '\\' {
			escaped = true
			continue
		}
		if c == '"' {
			quoted = !quoted
			continue
		}
		if quoted {
			continue
		}
		switch c {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

type templateExprParser struct {
	text  string
	base  int
	pos   int
	issue *templateIssue
}

func parseTemplateExpression(text string, base int) (*templateExpr, []templateIssue) {
	p := &templateExprParser{text: text, base: base}
	expression := p.parseExpression()
	if expression == nil {
		if p.issue == nil {
			p.fail("invalid expression in %{...}", p.pos, p.pos+1)
		}
		return nil, []templateIssue{*p.issue}
	}
	p.skipSpaces()
	if p.pos != len(p.text) {
		p.fail("unexpected "+p.remainingToken()+", expecting ')'", p.pos, len(p.text))
		return nil, []templateIssue{*p.issue}
	}
	return expression, nil
}

func (p *templateExprParser) parseExpression() *templateExpr {
	p.skipSpaces()
	if p.pos >= len(p.text) {
		p.fail("missing expression in %{...}", p.pos, p.pos)
		return nil
	}
	switch p.text[p.pos] {
	case '"':
		return p.parseString()
	case '%':
		return p.parseCSVReference()
	case '\\':
		return p.parseMatchReference()
	}
	if p.text[p.pos] >= '0' && p.text[p.pos] <= '9' {
		start := p.pos
		for p.pos < len(p.text) && p.text[p.pos] >= '0' && p.text[p.pos] <= '9' {
			p.pos++
		}
		return &templateExpr{Kind: templateExprText, Start: p.base + start, End: p.base + p.pos}
	}
	r, _ := utf8.DecodeRuneInString(p.text[p.pos:])
	if !unicode.IsLetter(r) && r != '_' {
		p.fail("unexpected "+p.remainingToken()+", expecting ')'", p.pos, p.pos+1)
		return nil
	}
	start := p.pos
	end := templateIdentifierEnd(p.text, start)
	p.pos = end
	name := p.text[start:end]
	p.skipSpaces()
	if p.pos < len(p.text) && p.text[p.pos] == '(' {
		p.pos++
		call := &templateExpr{Kind: templateExprFunction, Name: name, Start: p.base + start}
		call.Args = p.parseArguments()
		p.skipSpaces()
		if p.pos >= len(p.text) || p.text[p.pos] != ')' {
			p.fail("unexpected "+p.remainingToken()+", expecting ')'", p.pos, len(p.text))
			return nil
		}
		p.pos++
		call.End = p.base + p.pos
		return call
	}
	return &templateExpr{Kind: templateExprHledgerField, Name: name, Start: p.base + start, End: p.base + end}
}

func (p *templateExprParser) parseArguments() []templateExpr {
	var args []templateExpr
	for {
		p.skipSpaces()
		if p.pos >= len(p.text) || p.text[p.pos] == ')' {
			return args
		}
		arg := p.parseExpression()
		if arg == nil {
			return args
		}
		args = append(args, *arg)
		p.skipSpaces()
		if p.pos < len(p.text) && p.text[p.pos] == ',' {
			p.pos++
			continue
		}
		return args
	}
}

func (p *templateExprParser) parseString() *templateExpr {
	start := p.pos
	p.pos++
	for p.pos < len(p.text) {
		switch p.text[p.pos] {
		case '\\':
			p.pos += 2
			continue
		case '"':
			p.pos++
			return &templateExpr{Kind: templateExprText, Start: p.base + start, End: p.base + p.pos}
		}
		p.pos++
	}
	p.fail("unexpected end of input, expecting '\"'", start, len(p.text))
	return nil
}

func (p *templateExprParser) parseCSVReference() *templateExpr {
	start := p.pos
	p.pos++
	if p.pos < len(p.text) && p.text[p.pos] == '(' {
		close := strings.IndexByte(p.text[p.pos+1:], ')')
		if close < 0 {
			p.fail("unexpected end of input, expecting ')'", start, len(p.text))
			return nil
		}
		end := p.pos + 1 + close
		expression := &templateExpr{Kind: templateExprCSVField, Name: p.text[p.pos+1 : end], Start: p.base + start, End: p.base + end + 1}
		p.pos = end + 1
		return expression
	}
	end := templateIdentifierEnd(p.text, p.pos)
	if end == p.pos {
		p.fail("unexpected %, expecting a field name", start, start+1)
		return nil
	}
	expression := &templateExpr{Kind: templateExprCSVField, Name: p.text[p.pos:end], Start: p.base + start, End: p.base + end}
	p.pos = end
	return expression
}

func (p *templateExprParser) parseMatchReference() *templateExpr {
	start := p.pos
	p.pos++
	for p.pos < len(p.text) && p.text[p.pos] >= '0' && p.text[p.pos] <= '9' {
		p.pos++
	}
	if p.pos == start+1 {
		p.fail("unexpected \\, expecting a match group number", start, start+1)
		return nil
	}
	return &templateExpr{Kind: templateExprText, Start: p.base + start, End: p.base + p.pos}
}

func (p *templateExprParser) skipSpaces() {
	for p.pos < len(p.text) && (p.text[p.pos] == ' ' || p.text[p.pos] == '\t') {
		p.pos++
	}
}

func (p *templateExprParser) remainingToken() string {
	end := p.pos
	for end < len(p.text) && p.text[end] != ')' && p.text[end] != ',' && p.text[end] != ' ' && p.text[end] != '\t' {
		end++
	}
	if end == p.pos && p.pos < len(p.text) {
		end++
	}
	text := p.text[p.pos:end]
	if len(text) > 20 {
		text = text[:20] + "..."
	}
	return fmt.Sprintf("%q", text)
}

func (p *templateExprParser) fail(message string, start, end int) {
	if p.issue != nil {
		return
	}
	p.issue = &templateIssue{
		Message: message,
		Code:    "TEMPLATE_SYNTAX",
		Start:   p.base + start,
		End:     p.base + end,
	}
}

func validateTemplateExpression(expression templateExpr, declared map[string]bool, scan *templateScan) {
	switch expression.Kind {
	case templateExprCSVField:
		scan.Refs = append(scan.Refs, resolveTemplateRef(expression.Name, expression.Start, expression.End, declared))
	case templateExprHledgerField:
		name := expression.Name
		if templateFieldCannotBeRead(name) {
			scan.Issues = append(scan.Issues, templateIssue{
				Message: fmt.Sprintf("unknown hledger field %q. To refer to a CSV field, write %%%s", name, name),
				Code:    "UNKNOWN_HLEDGER_FIELD",
				Start:   expression.Start,
				End:     expression.End,
			})
			return
		}
		if !isHledgerTemplateField(name) {
			scan.Issues = append(scan.Issues, templateIssue{
				Message: fmt.Sprintf("unknown hledger field %q. To refer to a CSV field, write %%%s", name, name),
				Code:    "UNKNOWN_HLEDGER_FIELD",
				Start:   expression.Start,
				End:     expression.End,
			})
			return
		}
		scan.Hledger = append(scan.Hledger, name)
	case templateExprFunction:
		function, ok := templateFunctionsByName[expression.Name]
		if !ok {
			scan.Issues = append(scan.Issues, templateIssue{
				Message: fmt.Sprintf("unknown function %q", expression.Name),
				Code:    "UNKNOWN_TEMPLATE_FUNCTION",
				Start:   expression.Start,
				End:     expression.End,
			})
			return
		}
		if len(expression.Args) < function.MinArgs || function.MaxArgs >= 0 && len(expression.Args) > function.MaxArgs {
			scan.Issues = append(scan.Issues, templateIssue{
				Message: fmt.Sprintf("%s takes %s, but was given %d", function.Name, pluralizeArgs(function.MinArgs, function.MaxArgs), len(expression.Args)),
				Code:    "TEMPLATE_FUNCTION_ARITY",
				Start:   expression.Start,
				End:     expression.End,
			})
		}
		for _, arg := range expression.Args {
			validateTemplateExpression(arg, declared, scan)
		}
	}
}

func pluralizeArgs(minArgs, maxArgs int) string {
	if maxArgs < 0 {
		return fmt.Sprintf("at least %s", pluralize(minArgs, "argument"))
	}
	if minArgs == maxArgs {
		return pluralize(minArgs, "argument")
	}
	return fmt.Sprintf("%d to %d arguments", minArgs, maxArgs)
}

func templateFieldCannotBeRead(name string) bool {
	switch name {
	case "skip", "end", "merge", "amount-in", "amount-out":
		return true
	}
	return false
}

func isHledgerTemplateField(name string) bool {
	switch name {
	case "date", "date2", "status", "code", "description", "comment", "amount", "amount-in", "amount-out", "currency", "balance":
		return true
	}
	for _, prefix := range []string{"account", "amount", "currency", "balance"} {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		rest := name[len(prefix):]
		digits := 0
		for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
			digits++
		}
		if digits == 0 || digits > 2 {
			continue
		}
		if digits == len(rest) || rest[digits:] == "-in" || rest[digits:] == "-out" {
			return true
		}
	}
	return false
}

// effectiveFieldNames returns the mapping declared by the last fields
// directive. hledger replaces the whole mapping rather than merging names.
func effectiveFieldNames(rf *RulesFile) []string {
	if rf == nil || len(rf.FieldsDefs) == 0 {
		return nil
	}
	names := rf.FieldsDefs[len(rf.FieldsDefs)-1].Names
	seen := make(map[string]bool, len(names))
	result := make([]string, 0, len(names))
	for _, name := range names {
		if name != "" && !seen[name] {
			seen[name] = true
			result = append(result, name)
		}
	}
	return result
}

// templateDependencyIssue reports a cycle among hledger fields referenced by
// %{...} expressions.
func templateDependencyIssue(assignments []FieldAssignment) (string, ast.Range, bool) {
	graph := make(map[string][]string)
	index := make(map[string]FieldAssignment)
	for _, assignment := range assignments {
		scan := scanTemplateValue(assignment.Value, nil)
		index[assignment.Field] = assignment
		for _, name := range scan.Hledger {
			if name != assignment.Field {
				graph[assignment.Field] = append(graph[assignment.Field], name)
			}
		}
	}
	visiting := make(map[string]bool)
	visited := make(map[string]bool)
	var stack []string
	var cycle []string
	var visit func(string) bool
	visit = func(name string) bool {
		if visiting[name] {
			for i, entry := range stack {
				if entry == name {
					cycle = append([]string(nil), stack[i:]...)
					break
				}
			}
			return true
		}
		if visited[name] {
			return false
		}
		visiting[name] = true
		stack = append(stack, name)
		for _, next := range graph[name] {
			if visit(next) {
				return true
			}
		}
		stack = stack[:len(stack)-1]
		visiting[name] = false
		visited[name] = true
		return false
	}
	for name := range graph {
		if visit(name) {
			first := index[cycle[0]]
			rng := first.ValueRange
			if rng.Start == (ast.Position{}) {
				rng = first.Range
			}
			return "fields depend on each other in a loop: " + strings.Join(cycle, ", "), rng, true
		}
	}
	return "", ast.Range{}, false
}

// nextTopLevelSeparator returns the next sep offset outside %{...} and quoted
// strings, or -1.
func nextTopLevelSeparator(text string, start int, sep rune) int {
	depth := 0
	quoted := false
	escaped := false
	for i := start; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if escaped {
			escaped = false
			i += size
			continue
		}
		if quoted && r == '\\' {
			escaped = true
			i += size
			continue
		}
		if r == '"' {
			quoted = !quoted
			i += size
			continue
		}
		if !quoted {
			switch r {
			case '{':
				if i > 0 && text[i-1] == '%' {
					depth++
				}
			case '}':
				if depth > 0 {
					depth--
				}
			default:
				if depth == 0 && r == sep {
					return i
				}
			}
		}
		i += size
	}
	return -1
}
