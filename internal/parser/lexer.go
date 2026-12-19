package parser

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/juev/hledger-lsp/internal/target"
	"github.com/juev/hledger-lsp/internal/textutil"
)

type Lexer struct {
	input          string
	target         target.Target
	pos            int
	line           int
	column         int
	atStart        bool
	afterIndent    bool
	inTransaction  bool
	inDirective    bool
	directiveName  string
	inSubdirective bool
	onPostingLine  bool
	afterSign      bool
	afterNumber    bool
	virtualCloser  rune
	insideBraces   int
	prevType       TokenType
	prev2Type      TokenType
	prev3Type      TokenType
	// firstLineShift is the number of columns a skipped byte order mark takes on
	// line 1. Columns count runes of the original text, and the client counts the
	// mark as a character, so tokens on line 1 start after it.
	firstLineShift int
}

// NewLexer skips one leading UTF-8 byte order mark: hledger accepts exactly one
// at the start of a file. Token offsets and line-1 columns still count the
// mark, so they stay valid against the string the caller passed in.
func NewLexer(input string) *Lexer {
	return NewLexerForTarget(input, target.V1)
}

// NewLexerForTarget tokenizes input for the resolved hledger release line.
func NewLexerForTarget(input string, version target.Target) *Lexer {
	start, shift := 0, 0
	if strings.HasPrefix(input, textutil.BOM) {
		start, shift = len(textutil.BOM), 1
	}
	return &Lexer{
		input:          input,
		target:         version,
		firstLineShift: shift,
		pos:            start,
		line:           1,
		column:         1 + shift,
		atStart:        true,
		afterIndent:    false,
		inTransaction:  false,
		inDirective:    false,
		onPostingLine:  false,
		afterSign:      false,
		afterNumber:    false,
	}
}

func (l *Lexer) Next() Token {
	tok := l.scan()
	l.prev3Type, l.prev2Type, l.prevType = l.prev2Type, l.prevType, tok.Type
	return tok
}

func (l *Lexer) scan() Token {
	if l.pos >= len(l.input) {
		return l.makeToken(TokenEOF, "")
	}

	if l.atStart && l.isFirstColumn(l.line, l.column) {
		return l.scanLineStart()
	}

	return l.scanInLine()
}

func (l *Lexer) scanLineStart() Token {
	l.atStart = false

	// hledger treats a line starting with '*', '#' or ';' as a comment, which
	// makes org-mode outline headings legal in a journal. A '*' after the
	// indentation is a posting status mark and never reaches this branch.
	if l.peek() == ';' || l.peek() == '#' || l.peek() == '*' {
		return l.scanComment()
	}

	if l.isWhitespace(l.peek()) && l.peek() != '\n' {
		return l.scanIndent()
	}

	if l.isDigit(l.peek()) {
		return l.scanDate()
	}

	if l.isLetter(l.peek()) {
		return l.scanDirectiveOrAccount()
	}

	if l.peek() == '~' {
		startPos := l.position()
		l.advance()
		return Token{Type: TokenTilde, Value: "~", Pos: startPos, End: l.position()}
	}

	if l.peek() == '=' {
		startPos := l.position()
		l.advance()
		return Token{Type: TokenAutoRule, Value: "=", Pos: startPos, End: l.position()}
	}

	return l.scanInLine()
}

func (l *Lexer) scanInLine() Token {
	before := l.pos
	l.skipSpaces()
	glued := l.pos == before

	if l.pos >= len(l.input) {
		return l.makeToken(TokenEOF, "")
	}

	if l.inSubdirective {
		l.inSubdirective = false
		return l.scanSubdirectiveValue()
	}

	ch := l.peek()
	r := l.peekRune()

	postingAccount := l.afterIndent && l.onPostingLine
	accountDirective := l.prevType == TokenDirective && l.directiveName == "account"
	if (postingAccount || accountDirective) && unicode.IsDigit(r) {
		return l.scanAccount()
	}

	if l.punctuatedSymbolStarts(r, glued) {
		return l.scanCommoditySymbol()
	}

	switch {
	case ch == '\n':
		return l.scanNewline()
	case ch == ';':
		return l.scanComment()
	case ch == '#' && l.afterIndent:
		return l.scanComment()
	case ch == '(':
		if l.looksLikeVirtualAccount() {
			if !l.accountNameClosesWith(')') {
				return l.scanAccount()
			}
			l.virtualCloser = ')'
			startPos := l.position()
			l.advance()
			return Token{Type: TokenLParen, Value: "(", Pos: startPos, End: l.position()}
		}
		return l.scanCode()
	case ch == ')':
		startPos := l.position()
		l.advance()
		return Token{Type: TokenRParen, Value: ")", Pos: startPos, End: l.position()}
	case ch == '[':
		if l.looksLikeVirtualAccount() && !l.accountNameClosesWith(']') {
			return l.scanAccount()
		}
		if l.onPostingLine {
			l.virtualCloser = ']'
		}
		startPos := l.position()
		l.advance()
		return Token{Type: TokenLBracket, Value: "[", Pos: startPos, End: l.position()}
	case ch == ']':
		startPos := l.position()
		l.advance()
		return Token{Type: TokenRBracket, Value: "]", Pos: startPos, End: l.position()}
	case ch == '|':
		startPos := l.position()
		l.advance()
		return Token{Type: TokenPipe, Value: "|", Pos: startPos, End: l.position()}
	case ch == '{':
		return l.scanLBrace()
	case ch == '}':
		return l.scanRBrace()
	case ch == '@':
		// Header line: @ is part of description
		if l.inTransaction && !l.onPostingLine && !l.afterIndent {
			return l.scanText()
		}
		return l.scanAt()
	case ch == '=':
		return l.scanEquals()
	case ch == '*' || ch == '!':
		// Header line: only a mark right after the date is a status. Any later
		// one, such as the second '*' in "2024-01-01 * *STAR", is description.
		if l.inTransaction && !l.onPostingLine && !l.afterIndent && l.prevType != TokenDate {
			return l.scanText()
		}
		return l.scanStatus()
	case l.isCurrencySymbol(r):
		// Header line: currency symbols are part of description
		if l.inTransaction && !l.onPostingLine && !l.afterIndent {
			return l.scanText()
		}
		return l.scanCurrencySymbol()
	case ch == '"':
		// Header line: quotes are part of description
		if l.inTransaction && !l.onPostingLine && !l.afterIndent {
			return l.scanText()
		}
		return l.scanQuotedCommodity()
	case ch == '-' || ch == '+':
		// Header line: a sign is part of the description
		if l.inTransaction && !l.onPostingLine && !l.afterIndent {
			return l.scanText()
		}
		if l.nextIsCurrencySymbol() || l.nextIsLetterCommodity() || l.nextIsDigit() || l.signStartsPostingAmount() {
			return l.scanSign()
		}
		return l.scanText()
	case ch == '.' && l.startsLeadingDecimalNumber():
		return l.scanNumber()
	case ch == ',' && l.startsLeadingCommaNumber():
		return l.scanNumber()
	case l.isDigit(ch):
		if l.looksLikeDate() {
			return l.scanDate()
		}
		// Header line: digits are part of description. A clock time in a payee
		// ("2024-01-15 09:30 gym") is description text, not a time token, so this
		// check must come before the time branch.
		if l.inTransaction && !l.onPostingLine && !l.afterIndent {
			return l.scanText()
		}
		// hledger allows a clock time between the date and the commodity of a P
		// directive.
		if l.looksLikeTime() {
			return l.scanTime()
		}
		return l.scanNumber()
	case l.isAccountStart(ch) || l.isAccountStartRune(r):
		// Header line: letters are part of description
		if l.inTransaction && !l.onPostingLine && !l.afterIndent {
			return l.scanText()
		}
		// afterIndent = true → subdirective line or posting line
		if l.afterIndent {
			if l.inDirective {
				return l.scanSubdirectiveContent() // Subdirective line
			}
			return l.scanAccount() // Posting line
		}
		// After sign or number → Commodity (amount context)
		if l.afterSign || l.afterNumber {
			// Check for multi-char currency (AU$, CA$, etc.)
			if l.looksLikeMultiCharCurrency() {
				return l.scanMultiCharCurrency()
			}
			return l.scanCommodityOrText()
		}
		// Posting line after account → Commodity (even if not in transaction)
		if l.onPostingLine {
			// Check for multi-char currency (AU$, CA$, etc.)
			if l.looksLikeMultiCharCurrency() {
				return l.scanMultiCharCurrency()
			}
			return l.scanCommodityOrText()
		}
		// The price of a P directive: "P 2024-01-01 A EUR 5"
		if l.inPriceAmountSlot() {
			if l.looksLikeMultiCharCurrency() {
				return l.scanMultiCharCurrency()
			}
			return l.scanCommodityOrText()
		}
		// In directive context → check if it's an account, otherwise single-word argument
		if l.inDirective {
			if l.directiveName == "account" || l.directiveName == "bucket" || l.directiveName == "A" {
				return l.scanAccount()
			}
			// A P directive holds no account, and a colon in its price belongs
			// to a commodity symbol.
			if l.directiveName != "P" && l.looksLikeAccount() {
				return l.scanAccount()
			}
			return l.scanDirectiveArg()
		}
		// Not in transaction and not on posting line → could be account (directive line) or text
		if !l.inTransaction {
			if l.looksLikeAccount() {
				return l.scanAccount()
			}
			return l.scanText()
		}
		// Header line → Text
		return l.scanText()
	case ch == ',' && l.insideBraces > 0:
		startPos := l.position()
		l.advance()
		return Token{Type: TokenText, Value: ",", Pos: startPos, End: l.position()}
	default:
		return l.scanText()
	}
}

func (l *Lexer) scanDate() Token {
	start := l.pos
	startPos := l.position()

	for l.pos < len(l.input) {
		ch := l.peek()
		if l.isDigit(ch) || ch == '-' || ch == '/' || ch == '.' {
			l.advance()
		} else {
			break
		}
	}

	value := l.input[start:l.pos]
	// Only set inTransaction if date is at column 1 (transaction header, not directive)
	if l.isFirstColumn(startPos.Line, startPos.Column) {
		l.inTransaction = true
	}
	return Token{Type: TokenDate, Value: value, Pos: startPos, End: l.position()}
}

func (l *Lexer) scanStatus() Token {
	startPos := l.position()
	ch := l.peek()
	l.advance()
	return Token{Type: TokenStatus, Value: string(ch), Pos: startPos, End: l.position()}
}

func (l *Lexer) scanCode() Token {
	startPos := l.position()
	l.advance()

	start := l.pos
	for l.pos < len(l.input) && l.peek() != ')' && l.peek() != '\n' {
		l.advance()
	}
	value := l.input[start:l.pos]

	if l.pos < len(l.input) && l.peek() == ')' {
		l.advance()
	}

	return Token{Type: TokenCode, Value: value, Pos: startPos, End: l.position()}
}

func (l *Lexer) scanComment() Token {
	startPos := l.position()
	l.advance()

	start := l.pos
	for l.pos < len(l.input) && l.peek() != '\n' {
		l.advance()
	}

	value := l.input[start:l.pos]
	return Token{Type: TokenComment, Value: value, Pos: startPos, End: l.position()}
}

func (l *Lexer) scanIndent() Token {
	start := l.pos
	startPos := l.position()

	for l.pos < len(l.input) && l.isWhitespace(l.peek()) && l.peek() != '\n' {
		l.advance()
	}

	value := l.input[start:l.pos]
	// Indent indicates start of posting line (account + amount) or subdirective
	l.afterIndent = true
	l.afterNumber = false
	l.afterSign = false
	if !l.inDirective {
		l.onPostingLine = true // Only for transactions
	}
	return Token{Type: TokenIndent, Value: value, Pos: startPos, End: l.position()}
}

func (l *Lexer) scanNewline() Token {
	startPos := l.position()
	l.advance()
	l.line++
	l.column = 1
	l.atStart = true
	l.afterIndent = false
	l.onPostingLine = false
	l.afterNumber = false
	l.afterSign = false
	l.virtualCloser = 0
	l.insideBraces = 0
	// Check if next line starts at column 1 (not indented) - this ends the transaction or directive
	if l.pos < len(l.input) && !l.isWhitespace(l.peek()) {
		l.inTransaction = false
		l.inDirective = false
		l.directiveName = ""
	}
	return Token{Type: TokenNewline, Value: "\n", Pos: startPos, End: l.position()}
}

func (l *Lexer) scanAccount() Token {
	start := l.pos
	startPos := l.position()
	lastNonSpace := start
	lastNonSpaceColumn := l.column

	for l.pos < len(l.input) {
		r, size := utf8.DecodeRuneInString(l.input[l.pos:])

		if r == ' ' || r == '\t' {
			if l.pos+1 < len(l.input) && isSpaceOrTab(l.input[l.pos+1]) {
				break
			}
			l.pos += size
			l.column++
			continue
		}

		if l.virtualCloser != 0 && r == l.virtualCloser {
			l.virtualCloser = 0
			break
		}

		if isAccountTerminator(r) {
			break
		}

		l.pos += size
		l.column++
		lastNonSpace = l.pos
		lastNonSpaceColumn = l.column
	}

	// hledger reads a lone tab inside an account name as a single space, so
	// "a:b<TAB>c" and "a:b c" name the same account. The replacement keeps the
	// byte length, so offsets into the source stay valid.
	value := strings.ReplaceAll(l.input[start:lastNonSpace], "\t", " ")
	endPos := Position{Line: startPos.Line, Column: lastNonSpaceColumn, Offset: lastNonSpace}
	l.afterIndent = false
	return Token{Type: TokenAccount, Value: value, Pos: startPos, End: endPos}
}

// isAccountTerminator returns true for characters that end account names in hledger format.
// An account name ends at a line break or at two consecutive whitespace
// characters, where a tab counts as one: a single tab or space is part of the
// name. scanAccount checks for the whitespace pair before calling this.
func isAccountTerminator(r rune) bool {
	return r == '\n' || r == '\r'
}

// accountNameClosesWith reports whether the account name that starts at the
// current position ends with closer. hledger takes a posting as virtual only
// then; "(a:b) 5" with a single separating space is a regular account named
// "(a:b) 5".
func (l *Lexer) accountNameClosesWith(closer byte) bool {
	last := byte(0)
	for i := l.pos; i < len(l.input); i++ {
		ch := l.input[i]
		if ch == '\n' || ch == '\r' {
			break
		}
		if isSpaceOrTab(ch) {
			if i+1 < len(l.input) && isSpaceOrTab(l.input[i+1]) {
				break
			}
			continue
		}
		last = ch
	}
	return last == closer
}

func isSpaceOrTab(ch byte) bool {
	return ch == ' ' || ch == '\t'
}

func (l *Lexer) scanNumber() Token {
	start := l.pos
	startPos := l.position()

	hasDigits := false

	for l.pos < len(l.input) {
		ch := l.peek()
		switch {
		case l.isDigit(ch):
			hasDigits = true
			l.advance()
		case ch == '.' || ch == ',':
			l.advance()
		case ch == ' ' && l.pos+1 < len(l.input) && l.isDigit(l.input[l.pos+1]):
			l.advance()
		case l.target == target.V2 && (ch == '_' || ch == '\'') && l.pos+1 < len(l.input) && l.isDigit(l.input[l.pos+1]):
			l.advance()
		case (ch == 'E' || ch == 'e') && hasDigits:
			nextPos := l.pos + 1
			if nextPos < len(l.input) && (l.input[nextPos] == '+' || l.input[nextPos] == '-') {
				nextPos++
			}
			if nextPos >= len(l.input) || !l.isDigit(l.input[nextPos]) {
				goto done
			}
			l.advance()
			if l.pos < len(l.input) && (l.peek() == '+' || l.peek() == '-') {
				l.advance()
			}
		default:
			goto done
		}
	}
done:

	value := l.input[start:l.pos]
	l.afterNumber = true // Mark that we just scanned a number (amount context continues)
	return Token{Type: TokenNumber, Value: value, Pos: startPos, End: l.position()}
}

// looksLikeTime reports whether the input at the current position is a clock
// time such as "09:30" or "9:30:15". hledger accepts a time between the date and
// the commodity of a P (price) directive.
func (l *Lexer) looksLikeTime() bool {
	digits := 0
	for i := l.pos; i < len(l.input) && l.isDigit(l.input[i]); i++ {
		digits++
	}
	if digits == 0 || digits > 2 || l.pos+digits >= len(l.input) || l.input[l.pos+digits] != ':' {
		return false
	}

	minutes := 0
	for i := l.pos + digits + 1; i < len(l.input) && l.isDigit(l.input[i]); i++ {
		minutes++
	}
	return minutes == 2
}

func (l *Lexer) scanTime() Token {
	start := l.pos
	startPos := l.position()

	for l.pos < len(l.input) && (l.isDigit(l.peek()) || l.peek() == ':') {
		l.advance()
	}

	return Token{Type: TokenTime, Value: l.input[start:l.pos], Pos: startPos, End: l.position()}
}

func (l *Lexer) scanCurrencySymbol() Token {
	startPos := l.position()
	r, size := utf8.DecodeRuneInString(l.input[l.pos:])
	l.pos += size
	l.column++
	return Token{Type: TokenCommodity, Value: string(r), Pos: startPos, End: l.position()}
}

// scanCommoditySymbol scans the longest run of symbol characters as one
// commodity, the way hledger reads an unquoted symbol: "$,", "EUR,", "(x)".
func (l *Lexer) scanCommoditySymbol() Token {
	start := l.pos
	startPos := l.position()
	for l.pos < len(l.input) {
		r, _ := utf8.DecodeRuneInString(l.input[l.pos:])
		if !isSymbolRune(r) {
			break
		}
		l.advance()
	}
	l.afterSign = false
	l.afterNumber = false
	return Token{Type: TokenCommodity, Value: l.input[start:l.pos], Pos: startPos, End: l.position()}
}

// punctuatedSymbolStarts reports whether the run of symbol characters at the
// current position is a commodity that the letter and currency-sign rules cannot
// read whole: it holds a character that is not a letter, such as the comma in
// "$,5" or the bang in "5 EUR!". A run of letters keeps its own rule, which also
// lets a suffix symbol carry digits. glued is true when no space separates the
// run from the previous token.
func (l *Lexer) punctuatedSymbolStarts(r rune, glued bool) bool {
	if !isSymbolRune(r) || unicode.Is(unicode.Zs, r) || !l.commodityExpected(r, glued) {
		return false
	}
	punctuated := false
	parens, brackets := 0, 0
	for pos := l.pos; pos < len(l.input); {
		r, size := utf8.DecodeRuneInString(l.input[pos:])
		if !isSymbolRune(r) {
			break
		}
		switch r {
		case '(':
			parens++
		case ')':
			parens--
		case '[':
			brackets++
		case ']':
			brackets--
		}
		punctuated = punctuated || !unicode.IsLetter(r)
		pos += size
	}
	// After a number an unclosed "(" or "[" starts a lot annotation or a note
	// that is cut short; the lot and note rules report that, with a message
	// that names it.
	if l.prevType == TokenNumber && (parens > 0 || brackets > 0) {
		return false
	}
	return punctuated
}

// commodityExpected reports whether a commodity symbol may begin at the current
// position: where an amount starts or right after its number, in a posting, in
// a D directive, in a P directive for the priced commodity and for the price.
// After a complete amount a bracket or parenthesis opens a lot annotation, so
// it never starts a symbol there.
func (l *Lexer) commodityExpected(r rune, glued bool) bool {
	postingSlot := l.onPostingLine && !l.afterIndent
	priceSlot := l.inPriceAmountSlot()
	defaultSlot := l.inDirective && l.directiveName == "D"
	pricedCommodity := l.inDirective && l.directiveName == "P" && (l.prevType == TokenDate || l.prevType == TokenTime)
	if !postingSlot && !priceSlot && !defaultSlot && !pricedCommodity {
		return false
	}

	switch l.prevType {
	case TokenAccount:
		// "(a)" and "[a]" close right after the account name.
		return postingSlot && (!glued || (r != ')' && r != ']'))
	case TokenRParen, TokenRBracket:
		return postingSlot && l.prev2Type == TokenAccount
	case TokenAt, TokenAtAt, TokenEquals, TokenDoubleEquals, TokenEqualsStar, TokenDoubleEqualsStar, TokenLBrace, TokenDoubleLBrace:
		return postingSlot
	case TokenSign:
		return !isCommodityToken(l.prev2Type)
	case TokenNumber:
		// A prefix symbol already names the amount's commodity, so what follows
		// its number is an annotation, not a second symbol.
		if l.hasPrefixCommodity() {
			return false
		}
		// "[2024-01-01]" and "(note)" end in a closer that belongs to an open
		// annotation, not to a symbol.
		return !l.closesOpenGroup(r)
	case TokenDirective:
		return defaultSlot
	case TokenDate, TokenTime:
		return pricedCommodity
	case TokenText, TokenCommodity, TokenQuotedCommodity:
		// The commodity just read is the one a P directive prices when the date
		// or time came before it, and the price follows.
		return priceSlot && (l.prev2Type == TokenDate || l.prev2Type == TokenTime)
	}
	return false
}

// hasPrefixCommodity reports whether the number just scanned follows a symbol
// written before it, with or without a sign between them.
func (l *Lexer) hasPrefixCommodity() bool {
	switch {
	case isCommodityToken(l.prev2Type):
		return true
	case l.prev2Type == TokenSign:
		return isCommodityToken(l.prev3Type)
	}
	return false
}

// closesOpenGroup reports whether r closes a "[" or "(" that is still open on
// the current line.
func (l *Lexer) closesOpenGroup(r rune) bool {
	var opener rune
	switch r {
	case ']':
		opener = '['
	case ')':
		opener = '('
	default:
		return false
	}
	lineStart := strings.LastIndexByte(l.input[:l.pos], '\n') + 1
	open := 0
	for _, c := range l.input[lineStart:l.pos] {
		switch c {
		case opener:
			open++
		case r:
			open--
		}
	}
	return open > 0
}

func (l *Lexer) scanMultiCharCurrency() Token {
	startPos := l.position()

	// Scan 2 uppercase letters
	prefix := l.input[l.pos : l.pos+2]
	l.pos += 2
	l.column += 2

	// Scan the currency symbol
	r, size := utf8.DecodeRuneInString(l.input[l.pos:])
	l.pos += size
	l.column++

	value := prefix + string(r)
	return Token{Type: TokenCommodity, Value: value, Pos: startPos, End: l.position()}
}

func (l *Lexer) scanQuotedCommodity() Token {
	startPos := l.position()
	l.advance()

	start := l.pos
	// hledger does not read a quoted commodity that contains `;`: the quote is
	// left unterminated and the `;` starts a comment.
	for l.pos < len(l.input) && l.peek() != '"' && l.peek() != '\n' && l.peek() != ';' {
		l.advance()
	}
	value := l.input[start:l.pos]

	if l.pos < len(l.input) && l.peek() == '"' {
		l.advance()
	}

	return Token{Type: TokenQuotedCommodity, Value: value, Pos: startPos, End: l.position()}
}

func (l *Lexer) scanLBrace() Token {
	startPos := l.position()
	l.advance()
	// A lot price starts a new amount, possibly with a prefix commodity, so the
	// number before it must not make the symbol take its digits.
	l.afterNumber = false
	l.afterSign = false

	if l.pos < len(l.input) && l.peek() == '{' {
		l.advance()
		l.insideBraces++
		return Token{Type: TokenDoubleLBrace, Value: "{{", Pos: startPos, End: l.position()}
	}

	l.insideBraces++
	return Token{Type: TokenLBrace, Value: "{", Pos: startPos, End: l.position()}
}

func (l *Lexer) scanRBrace() Token {
	startPos := l.position()
	l.advance()

	if l.pos < len(l.input) && l.peek() == '}' {
		l.advance()
		if l.insideBraces > 0 {
			l.insideBraces--
		}
		return Token{Type: TokenDoubleRBrace, Value: "}}", Pos: startPos, End: l.position()}
	}

	if l.insideBraces > 0 {
		l.insideBraces--
	}
	return Token{Type: TokenRBrace, Value: "}", Pos: startPos, End: l.position()}
}

func (l *Lexer) scanAt() Token {
	startPos := l.position()
	l.advance()
	// A cost starts a new amount, possibly with a prefix commodity.
	l.afterNumber = false
	l.afterSign = false

	if l.pos < len(l.input) && l.peek() == '@' {
		l.advance()
		return Token{Type: TokenAtAt, Value: "@@", Pos: startPos, End: l.position()}
	}

	return Token{Type: TokenAt, Value: "@", Pos: startPos, End: l.position()}
}

func (l *Lexer) scanEquals() Token {
	startPos := l.position()
	l.advance()
	// A balance assertion starts a new amount, possibly with a prefix commodity.
	l.afterNumber = false
	l.afterSign = false

	if l.pos < len(l.input) && l.peek() == '=' {
		l.advance()
		if l.pos < len(l.input) && l.peek() == '*' {
			l.advance()
			return Token{Type: TokenDoubleEqualsStar, Value: "==*", Pos: startPos, End: l.position()}
		}
		return Token{Type: TokenDoubleEquals, Value: "==", Pos: startPos, End: l.position()}
	}

	if l.pos < len(l.input) && l.peek() == '*' {
		l.advance()
		return Token{Type: TokenEqualsStar, Value: "=*", Pos: startPos, End: l.position()}
	}

	return Token{Type: TokenEquals, Value: "=", Pos: startPos, End: l.position()}
}

func (l *Lexer) scanDirectiveOrAccount() Token {
	start := l.pos
	startPos := l.position()

	// First, scan only letters (for directives like Y, P, D)
	for l.pos < len(l.input) && l.isLetter(l.peek()) {
		l.advance()
	}

	word := l.input[start:l.pos]

	// Check for single-letter directives first (Y, P, D)
	if isDirective(word) {
		l.afterIndent = false
		l.inDirective = true
		l.directiveName = word
		return Token{Type: TokenDirective, Value: word, Pos: startPos, End: l.position()}
	}

	// Check for multi-word directives with hyphens (e.g., "decimal-mark")
	if l.peek() == '-' {
		tempPos := l.pos
		tempCol := l.column
		l.advance() // skip hyphen

		// Scan the rest of the word
		for l.pos < len(l.input) && l.isLetter(l.peek()) {
			l.advance()
		}

		potentialDirective := l.input[start:l.pos]
		if isDirective(potentialDirective) {
			l.afterIndent = false
			l.inDirective = true
			l.directiveName = potentialDirective
			return Token{Type: TokenDirective, Value: potentialDirective, Pos: startPos, End: l.position()}
		}

		// Not a directive, reset position
		l.pos = tempPos
		l.column = tempCol
	}

	// Reset to start so looksLikeAccount/scanAccount see the full token
	l.pos = start
	l.column = startPos.Column

	if l.looksLikeAccount() {
		return l.scanAccount()
	}

	return l.scanText()
}

func (l *Lexer) scanCommodityOrText() Token {
	start := l.pos
	startPos := l.position()

	// Header line: everything is Text (description)
	if l.inTransaction && !l.onPostingLine {
		return l.scanText()
	}

	// Posting line or after sign/number (amount context): scan commodity
	// Prefix commodity (no number yet): USD222 → USD + 222 (letters only)
	// Suffix commodity (after number): 10 USD2024 → 10 + USD2024 (letters+digits)
	// After sign without space: -USD222 → - + USD + 222 (letters only)
	if l.afterSign || !l.afterNumber {
		// Scan letters only (prefix commodity or right after sign)
		for l.pos < len(l.input) {
			r := l.peekRune()
			if r == 0 || !unicode.IsLetter(r) {
				break
			}
			l.advance()
		}
	} else {
		// Scan letters and digits together (suffix commodity after number)
		for l.pos < len(l.input) {
			r := l.peekRune()
			if r == 0 {
				break
			}
			// Stop at whitespace or special amount-related characters
			if unicode.IsSpace(r) || r == ';' || r == '@' || r == '=' || r == '(' || r == ')' || r == '[' || r == ']' {
				break
			}
			if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
				break
			}
			l.advance()
		}
	}

	value := l.input[start:l.pos]
	if len(value) > 0 {
		l.afterSign = false   // Reset after consuming commodity
		l.afterNumber = false // Reset after consuming commodity
		return Token{Type: TokenCommodity, Value: value, Pos: startPos, End: l.position()}
	}

	return l.scanText()
}

func (l *Lexer) scanText() Token {
	start := l.pos
	startPos := l.position()

	for l.pos < len(l.input) {
		ch := l.peek()
		if ch == '\n' || ch == ';' || ch == '|' {
			break
		}
		l.advance()
	}

	value := strings.TrimSpace(l.input[start:l.pos])
	return Token{Type: TokenText, Value: value, Pos: startPos, End: l.position()}
}

// scanDirectiveArg scans a single word argument for directives (e.g., "EUR" in "P 2024-01-15 EUR $1.08")
// This allows subsequent tokens (like "$1.08") to be scanned separately
func (l *Lexer) scanDirectiveArg() Token {
	start := l.pos
	startPos := l.position()

	// Scan word (letters, digits, and dots for filenames)
	for l.pos < len(l.input) {
		r := l.peekRune()
		if r == 0 {
			break
		}
		// Stop at whitespace or special characters
		if unicode.IsSpace(r) || r == ';' || r == '|' {
			break
		}
		// For simple words: letters and digits
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '.' && r != '/' && r != '_' && r != '-' {
			break
		}
		l.advance()
	}

	value := l.input[start:l.pos]
	if len(value) > 0 {
		return Token{Type: TokenText, Value: value, Pos: startPos, End: l.position()}
	}
	return l.scanText()
}

// scanSubdirectiveContent scans content of subdirective lines (after indent in directive context)
func (l *Lexer) scanSubdirectiveContent() Token {
	start := l.pos
	startPos := l.position()

	for l.pos < len(l.input) && l.isLetter(l.peek()) {
		l.advance()
	}
	word := l.input[start:l.pos]

	if isSubdirective(word) {
		l.afterIndent = false
		l.inSubdirective = true
		return Token{Type: TokenDirective, Value: word, Pos: startPos, End: l.position()}
	}

	l.pos = start
	l.column = startPos.Column

	for l.pos < len(l.input) {
		ch := l.peek()
		if ch == '\n' || ch == ';' {
			break
		}
		l.advance()
	}

	value := strings.TrimSpace(l.input[start:l.pos])
	l.afterIndent = false
	return Token{Type: TokenText, Value: value, Pos: startPos, End: l.position()}
}

func (l *Lexer) peek() byte {
	if l.pos >= len(l.input) {
		return 0
	}
	return l.input[l.pos]
}

func (l *Lexer) peekRune() rune {
	if l.pos >= len(l.input) {
		return 0
	}
	r, _ := utf8.DecodeRuneInString(l.input[l.pos:])
	return r
}

func (l *Lexer) advance() {
	if l.pos < len(l.input) {
		_, size := utf8.DecodeRuneInString(l.input[l.pos:])
		l.pos += size
		l.column++
	}
}

func (l *Lexer) skipSpaces() {
	ch := l.peek()
	if ch == ' ' || ch == '\t' {
		// Space/tab after sign means commodity should include digits (like "- USD2024")
		// afterNumber stays true to indicate we're in suffix commodity context
		l.afterSign = false
		for l.pos < len(l.input) {
			ch = l.peek()
			if ch != ' ' && ch != '\t' {
				break
			}
			l.advance()
		}
	}
}

func (l *Lexer) position() Position {
	return Position{Line: l.line, Column: l.column, Offset: l.pos}
}

func (l *Lexer) positionAt(offset int) Position {
	offset = max(0, min(offset, len(l.input)))
	// Amounts start behind the scanner and can end ahead of it. Counting
	// from the start of the file for each endpoint makes parsing quadratic.
	line := l.line
	if offset < l.pos {
		line -= strings.Count(l.input[offset:l.pos], "\n")
	} else {
		line += strings.Count(l.input[l.pos:offset], "\n")
	}
	lineStart := strings.LastIndexByte(l.input[:offset], '\n') + 1
	column := 1 + utf8.RuneCountInString(l.input[lineStart:offset])
	return Position{Line: line, Column: column, Offset: offset}
}

// seekTo moves the lexer to offset on the current line, after an expression
// parser has consumed text the regular token scanner cannot delimit.
func (l *Lexer) seekTo(offset int) {
	pos := l.positionAt(offset)
	l.pos, l.line, l.column = pos.Offset, pos.Line, pos.Column
	l.atStart = false
	l.afterIndent = false
	l.afterSign = false
	l.afterNumber = true
}

func (l *Lexer) makeToken(typ TokenType, value string) Token {
	pos := l.position()
	return Token{Type: typ, Value: value, Pos: pos, End: pos}
}

// isFirstColumn reports whether column is where a line starts, which is one
// column further on line 1 of a text that begins with a byte order mark.
func (l *Lexer) isFirstColumn(line, column int) bool {
	if line == 1 {
		return column == 1+l.firstLineShift
	}
	return column == 1
}

func (l *Lexer) isWhitespace(ch byte) bool {
	return ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r'
}

func (l *Lexer) isDigit(ch byte) bool {
	return ch >= '0' && ch <= '9'
}

func (l *Lexer) isLetter(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
}

func isUpperASCII(ch byte) bool {
	return ch >= 'A' && ch <= 'Z'
}

func (l *Lexer) isAccountStart(ch byte) bool {
	return l.isLetter(ch)
}

func (l *Lexer) isAccountStartRune(r rune) bool {
	return unicode.IsLetter(r)
}

func (l *Lexer) isCurrencySymbol(r rune) bool {
	return unicode.Is(unicode.Sc, r)
}

func (l *Lexer) looksLikeMultiCharCurrency() bool {
	if l.pos+3 > len(l.input) {
		return false
	}

	// Check for 2 uppercase ASCII letters followed by currency symbol
	if !isUpperASCII(l.input[l.pos]) || !isUpperASCII(l.input[l.pos+1]) {
		return false
	}

	r, _ := utf8.DecodeRuneInString(l.input[l.pos+2:])
	return l.isCurrencySymbol(r)
}

func (l *Lexer) nextIsCurrencySymbol() bool {
	if l.pos+1 >= len(l.input) {
		return false
	}
	r, _ := utf8.DecodeRuneInString(l.input[l.pos+1:])
	return l.isCurrencySymbol(r)
}

func (l *Lexer) nextIsDigit() bool {
	pos := l.pos + 1
	for pos < len(l.input) && isSpaceOrTab(l.input[pos]) {
		pos++
	}
	if pos >= len(l.input) {
		return false
	}
	return l.isDigit(l.input[pos])
}

func (l *Lexer) nextIsLetterCommodity() bool {
	pos := l.pos + 1
	if pos >= len(l.input) {
		return false
	}
	if !l.isLetter(l.input[pos]) {
		return false
	}
	for pos < len(l.input) && l.isLetter(l.input[pos]) {
		pos++
	}
	if pos >= len(l.input) {
		return false
	}
	ch := l.input[pos]
	if l.isDigit(ch) {
		return true
	}
	if (ch == '-' || ch == '+') && pos+1 < len(l.input) && l.isDigit(l.input[pos+1]) {
		return true
	}
	return false
}

// inPriceAmountSlot reports whether the lexer is past the commodity of a P
// directive, where the price is written the way a posting amount is.
func (l *Lexer) inPriceAmountSlot() bool {
	if !l.inDirective || l.directiveName != "P" {
		return false
	}
	switch l.prevType {
	case TokenDirective, TokenDate, TokenTime:
		return false
	}
	return true
}

// signStartsPostingAmount reports whether the sign at the current position
// belongs to an amount that writes the commodity after the sign, with spaces
// allowed in between: "-EUR 5", "- $5", `-"A B" 5`, "-.5". A second sign after
// the commodity may be followed by spaces as well: "-EUR - 5".
func (l *Lexer) signStartsPostingAmount() bool {
	if !l.onPostingLine && !l.inPriceAmountSlot() {
		return false
	}
	pos := l.pos + 1
	for pos < len(l.input) && isSpaceOrTab(l.input[pos]) {
		pos++
	}
	if pos >= len(l.input) {
		return false
	}
	switch r, size := utf8.DecodeRuneInString(l.input[pos:]); {
	case r == '"' || l.isCurrencySymbol(r):
		return true
	case r == '.':
		return pos+1 < len(l.input) && l.isDigit(l.input[pos+1])
	case isSymbolRune(r) && !unicode.Is(unicode.Zs, r):
		pos += size
		for pos < len(l.input) {
			r, size = utf8.DecodeRuneInString(l.input[pos:])
			if !isSymbolRune(r) {
				break
			}
			pos += size
		}
		for pos < len(l.input) && isSpaceOrTab(l.input[pos]) {
			pos++
		}
		if pos >= len(l.input) {
			return false
		}
		next := l.input[pos]
		if next == '-' || next == '+' {
			pos++
			for pos < len(l.input) && isSpaceOrTab(l.input[pos]) {
				pos++
			}
			next = 0
			if pos < len(l.input) {
				next = l.input[pos]
			}
		}
		return l.isDigit(next) || ((next == '.' || next == ',') && pos+1 < len(l.input) && l.isDigit(l.input[pos+1]))
	}
	return false
}

// startsLeadingDecimalNumber reports whether the "." at the current position
// begins an amount that omits the integer part, such as ".5 EUR". Account names
// and header text may start with a dot, so only the amount slot of a posting
// qualifies.
func (l *Lexer) startsLeadingDecimalNumber() bool {
	inAmountSlot := (l.onPostingLine && !l.afterIndent) || (l.inDirective && l.directiveName == "P")
	return inAmountSlot && l.pos+1 < len(l.input) && l.isDigit(l.input[l.pos+1])
}

// startsLeadingCommaNumber reports whether the "," at the current position
// begins a number that omits its integer part, such as "$ ,5". hledger reads a
// comma glued to a symbol, or at the start of an amount, as part of the symbol,
// so only a number that follows a prefix commodity and a space qualifies.
func (l *Lexer) startsLeadingCommaNumber() bool {
	if l.pos+1 >= len(l.input) || !l.isDigit(l.input[l.pos+1]) {
		return false
	}
	if (!l.onPostingLine || l.afterIndent) && !l.inPriceAmountSlot() {
		return false
	}
	switch l.prevType {
	case TokenCommodity, TokenQuotedCommodity:
		return true
	case TokenSign:
		return isCommodityToken(l.prev2Type)
	}
	return false
}

func (l *Lexer) scanSign() Token {
	startPos := l.position()
	sign := string(l.peek())
	l.advance()
	l.afterSign = true // Mark that we're right after a sign
	return Token{Type: TokenSign, Value: sign, Pos: startPos, End: l.position()}
}

func (l *Lexer) looksLikeAccount() bool {
	// On transaction header line, text is description, not account
	if l.inTransaction && !l.onPostingLine && !l.afterIndent && !l.atStart {
		return false
	}

	hasColon := false

	for i := l.pos; i < len(l.input); {
		r, size := utf8.DecodeRuneInString(l.input[i:])
		if r == ':' {
			hasColon = true
			i += size
		} else if r == ' ' {
			if i+1 < len(l.input) && l.input[i+1] == ' ' {
				break
			}
			i += size
		} else if r == '\t' || isAccountTerminator(r) {
			// A tab ends the candidate: the colon test only looks at the first
			// token of a directive argument or top-level line, and a colon in
			// a trailing "; comment: x" must not make it an account.
			break
		} else if r == '=' && l.inDirective {
			break
		} else {
			i += size
		}
	}

	// In posting context (after indent), accounts without colons are valid
	if l.afterIndent {
		return true
	}

	return hasColon
}

func (l *Lexer) looksLikeDate() bool {
	// On posting line, numbers are amounts, not dates
	if l.onPostingLine {
		return false
	}

	// Date format: YYYY-MM-DD (minimum 8 chars for YYYY-M-D, typical 10 for YYYY-MM-DD)
	// We require a SECOND separator to distinguish from numbers like 1000.00
	if l.pos+8 > len(l.input) {
		return false
	}

	// Check for 4-digit year
	for i := range 4 {
		if !l.isDigit(l.input[l.pos+i]) {
			return false
		}
	}

	// Check first separator
	sep := l.input[l.pos+4]
	if sep != '-' && sep != '/' && sep != '.' {
		return false
	}

	// Check month digit
	if !l.isDigit(l.input[l.pos+5]) {
		return false
	}

	// Find second separator position (after 1 or 2 digit month)
	secondSepPos := 6
	if l.pos+6 < len(l.input) && l.isDigit(l.input[l.pos+6]) {
		// Two-digit month
		secondSepPos = 7
	}

	// Require second separator to be a date (distinguishes 2024-01-15 from 1000.00)
	if l.pos+secondSepPos >= len(l.input) {
		return false
	}

	return l.input[l.pos+secondSepPos] == sep
}

func (l *Lexer) looksLikeVirtualAccount() bool {
	return l.onPostingLine && l.afterIndent
}

var directiveSet = map[string]struct{}{
	"account": {}, "alias": {}, "apply": {}, "assert": {}, "bucket": {}, "capture": {},
	"check": {}, "comment": {}, "commodity": {}, "D": {}, "decimal-mark": {}, "def": {},
	"define": {}, "end": {}, "eval": {}, "expr": {}, "include": {}, "payee": {}, "P": {},
	"tag": {}, "test": {}, "Y": {}, "year": {},
}

func isDirective(word string) bool {
	_, ok := directiveSet[word]
	return ok
}

var subdirectiveSet = map[string]struct{}{
	"alias": {}, "note": {}, "type": {}, "format": {}, "default": {},
}

func isSubdirective(word string) bool {
	_, ok := subdirectiveSet[word]
	return ok
}

func (l *Lexer) scanSubdirectiveValue() Token {
	start := l.pos
	startPos := l.position()

	for l.pos < len(l.input) {
		ch := l.peek()
		if ch == '\n' || ch == ';' {
			break
		}
		l.advance()
	}

	value := strings.TrimSpace(l.input[start:l.pos])
	return Token{Type: TokenText, Value: value, Pos: startPos, End: l.position()}
}
