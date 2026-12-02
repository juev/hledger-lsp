package rules

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/juev/hledger-lsp/internal/target"
	"github.com/juev/hledger-lsp/internal/textutil"
)

// DirectiveInfo holds the name and human-readable description of a top-level directive.
type DirectiveInfo struct {
	Name   string
	Detail string
}

// KnownDirectives is the single authoritative list of recognised top-level directives.
// Both the lexer and completion provider derive their data from this slice.
var KnownDirectives = []DirectiveInfo{
	{"skip", "skip N lines"},
	{"fields", "define CSV field names"},
	{"separator", "field separator character"},
	{"source", "source CSV file"},
	{"date-format", "date parsing format"},
	{"decimal-mark", "decimal mark character"},
	{"timezone", "timezone for dates"},
	{"encoding", "file encoding"},
	{"balance-type", "balance assertion type"},
	{"include", "include another rules file"},
	{"newest-first", "process rows newest-first"},
	{"intra-day-reversed", "intra-day rows are reversed"},
	{"archive", "archive processed files"},
	{"merge", "merge rows from the next records"},
}

// knownDirectives is a fast-lookup set derived from KnownDirectives.
var knownDirectives = func() map[string]bool {
	m := make(map[string]bool, len(KnownDirectives))
	for _, d := range KnownDirectives {
		m[d.Name] = true
	}
	return m
}()

// BuiltinFieldNames is the authoritative list of fixed field names offered in completions.
// Dynamic patterns (accountN, amountN-in, etc.) are validated by isBuiltinField but not listed here.
var BuiltinFieldNames = []string{
	"date", "date2", "status", "code", "description", "payee", "note",
	"comment",
	"account1", "account2", "account3",
	"amount", "amount1", "amount2", "amount-in", "amount-out",
	"currency", "currency1", "currency2",
	"balance", "balance1", "balance2",
}

var builtinFieldPrefixes = []string{"account", "amount", "currency", "balance", "comment"}

func isBuiltinField(name string) bool {
	switch name {
	case "date", "date2", "status", "code", "description", "payee", "note",
		"comment", "amount", "amount-in", "amount-out", "currency", "balance":
		return true
	}
	for _, p := range builtinFieldPrefixes {
		if strings.HasPrefix(name, p) {
			rest := name[len(p):]
			if rest == "" {
				return true
			}
			digits := 0
			for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
				digits++
			}
			suffix := rest[digits:]
			if suffix == "" || (digits > 0 && (suffix == "-in" || suffix == "-out")) {
				return true
			}
		}
	}
	return false
}

// ifTableSeparator reports whether line is an if table header ("if,account2,comment")
// and returns its separator: the character right after "if", which hledger accepts
// when it is neither alphanumeric nor whitespace.
func ifTableSeparator(line string) (rune, bool) {
	return tableSeparatorAfterPrefix(line, "if")
}

func tableSeparatorAfterPrefix(line, prefix string) (rune, bool) {
	rest, ok := strings.CutPrefix(line, prefix)
	if !ok || rest == "" {
		return 0, false
	}
	r, _ := utf8.DecodeRuneInString(rest)
	if r == utf8.RuneError || unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsSpace(r) {
		return 0, false
	}
	return r, true
}

// ifsTableHeader reports an hledger 2 "ifs | account2" header and the byte
// offset of its delimiter.
func ifsTableHeader(line string) (rune, int, bool) {
	rest, ok := strings.CutPrefix(line, "ifs")
	if !ok || rest == "" {
		return 0, 0, false
	}
	spaces := len(rest) - len(strings.TrimLeft(rest, " \t"))
	after := rest[spaces:]
	if after == "" {
		return 0, 0, false
	}
	r, _ := utf8.DecodeRuneInString(after)
	if r == utf8.RuneError || unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsSpace(r) {
		return 0, 0, false
	}
	return r, len(line) - len(after), true
}

// Lexer tokenises a rules file line-by-line.
type Lexer struct {
	target  target.Target
	lines   []string
	lineIdx int // 0-based current line index
	pending []Token
	offset  int // byte offset of start of current line
	// tableSep is the separator of the if table being lexed, or 0 outside one.
	// Like hledger, every line after a table header is a table row until a blank line.
	tableSep rune
	// firstLineShift is the number of columns a skipped byte order mark takes
	// on line 1.
	firstLineShift int
	keepLeadingBOM bool
}

func NewLexer(input string) *Lexer {
	return NewLexerForTarget(input, target.V1)
}

func NewLexerForTarget(input string, version target.Target) *Lexer {
	return &Lexer{target: version, lines: splitLines(input)}
}

func splitLines(input string) []string {
	return strings.Split(input, "\n")
}

// FirstColumn returns the column where text starts on line, which is one
// further on line 1 of an input that begins with a byte order mark. It is valid
// once the first line has been scanned.
func (l *Lexer) FirstColumn(line int) int {
	if line == 1 {
		return 1 + l.firstLineShift
	}
	return 1
}

func (l *Lexer) Next() Token {
	for len(l.pending) == 0 {
		if l.lineIdx >= len(l.lines) {
			return Token{Type: TokenEOF, Pos: Position{Line: l.lineIdx + 1, Column: 1, Offset: l.offset}}
		}

		rawLine := l.lines[l.lineIdx]
		line := strings.TrimRight(rawLine, "\r")
		lineNum := l.lineIdx + 1
		lineOffset := l.offset

		scanLine, scanOffset := line, lineOffset
		if l.lineIdx == 0 && !l.keepLeadingBOM && strings.HasPrefix(line, textutil.BOM) {
			scanLine, scanOffset = line[len(textutil.BOM):], lineOffset+len(textutil.BOM)
		}
		lineTokens := l.scanLine(scanLine, lineNum, scanOffset)
		if scanOffset != lineOffset {
			// The mark is one character to a client, so line-1 columns start one
			// further on; offsets already count its bytes.
			l.firstLineShift = 1
			for i := range lineTokens {
				lineTokens[i].Pos.Column += l.firstLineShift
				lineTokens[i].End.Column += l.firstLineShift
			}
		}
		l.lineIdx++
		l.offset += len(rawLine) + 1 // +1 for '\n'; rawLine includes \r for CRLF files

		// Append newline separator between lines (not after last line)
		if l.lineIdx < len(l.lines) {
			lineTokens = append(lineTokens, Token{
				Type:  TokenNewline,
				Value: "\n",
				Pos:   Position{Line: lineNum, Column: len(line) + 1, Offset: lineOffset + len(rawLine)},
				End:   Position{Line: lineNum, Column: len(line) + 2, Offset: lineOffset + len(rawLine) + 1},
			})
		}

		l.pending = lineTokens
	}

	tok := l.pending[0]
	l.pending = l.pending[1:]
	return tok
}

// scanLine returns the tokens for a single line (without EOF).
func (l *Lexer) scanLine(line string, lineNum int, baseOffset int) []Token {
	if l.tableSep != 0 {
		if strings.TrimSpace(line) == "" {
			l.tableSep = 0
			return nil
		}
		return scanIfTableRow(line, l.tableSep, lineNum, baseOffset)
	}

	if sep, ok := ifTableSeparator(line); ok {
		l.tableSep = sep
		return l.scanIfTableHeader(line, "if", len("if"), sep, lineNum, baseOffset)
	}
	if l.target == target.V2 {
		if sep, start, ok := ifsTableHeader(line); ok {
			l.tableSep = sep
			return l.scanIfTableHeader(line, "ifs", start, sep, lineNum, baseOffset)
		}
	}

	if line == "" {
		return nil
	}

	isIndented := line[0] == ' ' || line[0] == '\t'
	if isIndented {
		return l.scanIndentedLine(line, lineNum, baseOffset)
	}
	return l.scanTopLevelLine(line, lineNum, baseOffset)
}

func (l *Lexer) scanTopLevelLine(line string, lineNum int, baseOffset int) []Token {
	// Comments
	if line[0] == '#' || line[0] == ';' || line[0] == '*' {
		return []Token{{
			Type:  TokenComment,
			Value: line,
			Pos:   Position{Line: lineNum, Column: 1, Offset: baseOffset},
			End:   Position{Line: lineNum, Column: 1 + len(line), Offset: baseOffset + len(line)},
		}}
	}

	// "if" keyword
	if line == "if" || strings.HasPrefix(line, "if ") || strings.HasPrefix(line, "if\t") {
		return scanIfLine(line, lineNum, baseOffset)
	}

	// "end" keyword (standalone)
	if line == "end" {
		return []Token{{
			Type:  TokenEndKeyword,
			Value: "end",
			Pos:   Position{Line: lineNum, Column: 1, Offset: baseOffset},
			End:   Position{Line: lineNum, Column: 4, Offset: baseOffset + 3},
		}}
	}

	word, afterWord := splitWord(line)

	// Known directive
	if knownDirectives[word] && (word != "merge" || l.target == target.V2) {
		tokens := []Token{{
			Type:  TokenDirective,
			Value: word,
			Pos:   Position{Line: lineNum, Column: 1, Offset: baseOffset},
			End:   Position{Line: lineNum, Column: 1 + len(word), Offset: baseOffset + len(word)},
		}}
		if afterWord != "" {
			val := strings.TrimLeft(afterWord, " \t")
			if val != "" {
				valStart := len(line) - len(val)
				tokens = append(tokens, Token{
					Type:  TokenText,
					Value: val,
					Pos:   Position{Line: lineNum, Column: 1 + valStart, Offset: baseOffset + valStart},
					End:   Position{Line: lineNum, Column: 1 + len(line), Offset: baseOffset + len(line)},
				})
			}
		}
		return tokens
	}

	// Unindented field assignment
	if isBuiltinField(word) && afterWord != "" {
		return scanFieldAssignment(line, lineNum, baseOffset, 0)
	}

	// Fallback: plain text
	return []Token{{
		Type:  TokenText,
		Value: line,
		Pos:   Position{Line: lineNum, Column: 1, Offset: baseOffset},
		End:   Position{Line: lineNum, Column: 1 + len(line), Offset: baseOffset + len(line)},
	}}
}

func (l *Lexer) scanIndentedLine(line string, lineNum int, baseOffset int) []Token {
	indent := 0
	for indent < len(line) && (line[indent] == ' ' || line[indent] == '\t') {
		indent++
	}
	rest := line[indent:]
	if rest == "" {
		return nil
	}

	tokens := []Token{{
		Type:  TokenIndent,
		Value: line[:indent],
		Pos:   Position{Line: lineNum, Column: 1, Offset: baseOffset},
		End:   Position{Line: lineNum, Column: 1 + indent, Offset: baseOffset + indent},
	}}

	word, afterWord := splitWord(rest)
	if l.target == target.V2 && word == "merge" {
		tokens = append(tokens, Token{
			Type: TokenDirective, Value: "merge",
			Pos: Position{Line: lineNum, Column: 1 + indent, Offset: baseOffset + indent},
			End: Position{Line: lineNum, Column: 1 + indent + len(word), Offset: baseOffset + indent + len(word)},
		})
		if val := strings.TrimSpace(afterWord); val != "" {
			tokens = append(tokens, Token{Type: TokenText, Value: val, Pos: Position{Line: lineNum, Column: 2 + indent + len(word), Offset: baseOffset + indent + len(word) + 1}, End: Position{Line: lineNum, Column: 1 + len(line), Offset: baseOffset + len(line)}})
		}
		return tokens
	}
	fieldTokens := scanFieldAssignment(rest, lineNum, baseOffset+indent, indent)
	return append(tokens, fieldTokens...)
}

func scanFieldAssignment(text string, lineNum int, baseOffset int, indentLen int) []Token {
	word, afterWord := splitWord(text)
	col := indentLen + 1

	if isBuiltinField(word) {
		tokens := []Token{{
			Type:  TokenFieldName,
			Value: word,
			Pos:   Position{Line: lineNum, Column: col, Offset: baseOffset},
			End:   Position{Line: lineNum, Column: col + len(word), Offset: baseOffset + len(word)},
		}}
		if afterWord != "" {
			val := strings.TrimLeft(afterWord, " \t")
			if val != "" {
				valStart := len(text) - len(val)
				tokens = append(tokens, Token{
					Type:  TokenText,
					Value: val,
					Pos:   Position{Line: lineNum, Column: col + valStart, Offset: baseOffset + valStart},
					End:   Position{Line: lineNum, Column: col + len(text), Offset: baseOffset + len(text)},
				})
			}
		}
		return tokens
	}

	return []Token{{
		Type:  TokenText,
		Value: text,
		Pos:   Position{Line: lineNum, Column: col, Offset: baseOffset},
		End:   Position{Line: lineNum, Column: col + len(text), Offset: baseOffset + len(text)},
	}}
}

func scanIfLine(line string, lineNum int, baseOffset int) []Token {
	tokens := []Token{{
		Type:  TokenIfKeyword,
		Value: "if",
		Pos:   Position{Line: lineNum, Column: 1, Offset: baseOffset},
		End:   Position{Line: lineNum, Column: 3, Offset: baseOffset + 2},
	}}

	if len(line) > 2 {
		val := strings.TrimLeft(line[2:], " \t")
		if val != "" {
			valStart := len(line) - len(val)
			tokens = append(tokens, Token{
				Type:  TokenRegex,
				Value: val,
				Pos:   Position{Line: lineNum, Column: 1 + valStart, Offset: baseOffset + valStart},
				End:   Position{Line: lineNum, Column: 1 + len(line), Offset: baseOffset + len(line)},
			})
		}
	}
	return tokens
}

// scanIfTableHeader tokenises "if<sep>field<sep>field…" as the if keyword followed
// by separator and field-name tokens. Names that are not valid fields become text.
func (l *Lexer) scanIfTableHeader(line, keyword string, start int, sep rune, lineNum int, baseOffset int) []Token {
	tokens := []Token{{
		Type:  TokenIfKeyword,
		Value: keyword,
		Pos:   Position{Line: lineNum, Column: 1, Offset: baseOffset},
		End:   Position{Line: lineNum, Column: 1 + len(keyword), Offset: baseOffset + len(keyword)},
	}}
	return append(tokens, scanSeparatedCells(line, start, sep, lineNum, baseOffset, func(_ int, cell string) TokenType {
		if isIfTableField(strings.TrimSpace(cell), l.target) {
			return TokenFieldName
		}
		return TokenText
	})...)
}

func isIfTableField(name string, t target.Target) bool {
	return isBuiltinField(name) || name == "skip" || name == "end" || t == target.V2 && name == "merge"
}

// scanIfTableRow tokenises an if table row: the matcher up to the first separator,
// then one text token per non-empty value. Comment lines are allowed inside a table.
func scanIfTableRow(line string, sep rune, lineNum int, baseOffset int) []Token {
	content := strings.TrimLeft(line, " \t")
	if content != "" && strings.ContainsRune("#;*", rune(content[0])) {
		start := len(line) - len(content)
		return []Token{{
			Type:  TokenComment,
			Value: content,
			Pos:   Position{Line: lineNum, Column: 1 + start, Offset: baseOffset + start},
			End:   Position{Line: lineNum, Column: 1 + len(line), Offset: baseOffset + len(line)},
		}}
	}
	return scanSeparatedCells(line, 0, sep, lineNum, baseOffset, func(i int, _ string) TokenType {
		if i == 0 {
			return TokenRegex
		}
		return TokenText
	})
}

// scanSeparatedCells splits line[start:] on sep, emitting a separator token for each
// separator and a token of type cellType(i, cell) for each non-empty cell i.
func scanSeparatedCells(line string, start int, sep rune, lineNum int, baseOffset int, cellType func(i int, cell string) TokenType) []Token {
	var tokens []Token
	sepLen := utf8.RuneLen(sep)
	cellStart := start
	for i := 0; ; i++ {
		idx := nextTopLevelSeparator(line, cellStart, sep)
		cellEnd := len(line)
		if idx >= 0 {
			cellEnd = idx
		}
		if cell := line[cellStart:cellEnd]; cell != "" {
			tokens = append(tokens, Token{
				Type:  cellType(i, cell),
				Value: cell,
				Pos:   Position{Line: lineNum, Column: 1 + cellStart, Offset: baseOffset + cellStart},
				End:   Position{Line: lineNum, Column: 1 + cellEnd, Offset: baseOffset + cellEnd},
			})
		}
		if idx < 0 {
			return tokens
		}
		sepEnd := cellEnd + sepLen
		tokens = append(tokens, Token{
			Type:  TokenSeparator,
			Value: line[cellEnd:sepEnd],
			Pos:   Position{Line: lineNum, Column: 1 + cellEnd, Offset: baseOffset + cellEnd},
			End:   Position{Line: lineNum, Column: 1 + sepEnd, Offset: baseOffset + sepEnd},
		})
		cellStart = sepEnd
	}
}

func splitWord(s string) (word, rest string) {
	idx := strings.IndexAny(s, " \t")
	if idx == -1 {
		return s, ""
	}
	return s[:idx], s[idx:]
}

func firstWord(s string) string {
	if idx := strings.IndexAny(s, " \t"); idx != -1 {
		return s[:idx]
	}
	return s
}
