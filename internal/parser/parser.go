package parser

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/shopspring/decimal"

	"github.com/juev/hledger-lsp/internal/ast"
	"github.com/juev/hledger-lsp/internal/target"
)

// Parse error codes travel to the client on published diagnostics so editors and
// tooling can filter or group them without matching message text.
const (
	CodeParseError        = "PARSE_ERROR"
	CodeParseUnexpected   = "PARSE_UNEXPECTED"
	CodeInvalidDate       = "INVALID_DATE"
	CodeExpectedAmount    = "EXPECTED_AMOUNT"
	CodeExpectedCommodity = "EXPECTED_COMMODITY"
	CodeExpectedAccount   = "EXPECTED_ACCOUNT"
	CodeUnknownDirective  = "UNKNOWN_DIRECTIVE"
	CodeMalformedInclude  = "MALFORMED_INCLUDE"
	CodeInvalidAccount    = "INVALID_ACCOUNT"

	missingDecimalMarkMessage     = "commodity format needs a decimal mark, such as 1000.00 or 1.000,00 (1000. and 1000, also work)"
	fixatedCostUnsupportedMessage = "fixated costs ({=AMT}, @ =AMT) are not supported; use an ordinary cost (@ AMT) or cost basis ({AMT}), or for a fixed value, a separate commodity with a single P price"
)

// defaultYearForPartialDates supplies the year hledger assumes when a date is
// written without one (for example "01-15"). It is a variable so tests can pin it.
var defaultYearForPartialDates = func() int { return time.Now().Year() }

type yearState struct {
	year   int
	digits string
}

type ParseError struct {
	Message string
	Code    string
	Pos     Position
	End     Position
}

// Context contains parse-affecting state inherited by an included journal.
// Its fields stay private so callers can only pass snapshots returned by parser.
type Context struct {
	target                        target.Target
	defaultYear                   int
	defaultYearDigits             string
	decimalMark                   string
	decimalMarkExplicit           bool
	defaultCommodityDecimalMark   string
	defaultCommodityDecimalPlaces int32
	defaultCommoditySymbol        string
	defaultCommodityPosition      ast.CommodityPosition
	commodityDecimalMarks         map[string]string
	commodityAliases              map[string]string
	accountPrefixes               []string
	aliases                       []accountAlias
}

// NewContext returns an outer parse context for the resolved hledger target.
func NewContext(t target.Target) Context {
	return Context{target: t}
}

// Target returns the hledger release line this context parses for.
func (c Context) Target() target.Target {
	return c.target
}

// Equal reports whether a journal parsed under either context would parse the
// same way.
func (c Context) Equal(other Context) bool {
	return c.target == other.target &&
		c.defaultYear == other.defaultYear &&
		c.defaultYearDigits == other.defaultYearDigits &&
		c.decimalMark == other.decimalMark &&
		c.decimalMarkExplicit == other.decimalMarkExplicit &&
		c.defaultCommodityDecimalMark == other.defaultCommodityDecimalMark &&
		c.defaultCommodityDecimalPlaces == other.defaultCommodityDecimalPlaces &&
		c.defaultCommoditySymbol == other.defaultCommoditySymbol &&
		c.defaultCommodityPosition == other.defaultCommodityPosition &&
		maps.Equal(c.commodityDecimalMarks, other.commodityDecimalMarks) &&
		maps.Equal(c.commodityAliases, other.commodityAliases) &&
		slices.Equal(c.accountPrefixes, other.accountPrefixes) &&
		slices.Equal(c.aliases, other.aliases)
}

// ContextExports is the portion of a child context that an include may merge
// into its parent: declared commodity styles only.
type ContextExports struct {
	commodityDecimalMarks map[string]string
	commodityAliases      map[string]string
}

type IncludeResolver func(IncludeSite) ContextExports

type IncludeSite struct {
	Include ast.Include
	Context Context
}

type LocalItemKind uint8

const (
	LocalItemTransaction LocalItemKind = iota
	LocalItemPeriodicTransaction
	LocalItemAutoPostingRule
	LocalItemDirective
	LocalItemComment
	LocalItemInclude
)

type LocalItem struct {
	Kind  LocalItemKind
	Index int
}

type ContextCheckpoint struct {
	Offset  int
	Context Context
}

type ParseResult struct {
	Journal      *ast.Journal
	Items        []LocalItem
	IncludeSites []IncludeSite
	Checkpoints  []ContextCheckpoint
	Exports      ContextExports
}

func (e ParseError) Error() string {
	return fmt.Sprintf("%d:%d-%d:%d: %s", e.Pos.Line, e.Pos.Column, e.End.Line, e.End.Column, e.Message)
}

type Parser struct {
	lexer       *Lexer
	current     Token
	errors      []ParseError
	target      target.Target
	defaultYear int
	// defaultYearDigits is the Y year when it is too large for an int; see
	// ast.Date.YearDigits.
	defaultYearDigits             string
	decimalMark                   string
	decimalMarkExplicit           bool
	commodityDecimalMarks         map[string]string
	commodityAliases              map[string]string
	defaultCommodityDecimalMark   string
	defaultCommodityDecimalPlaces int32
	defaultCommoditySymbol        string
	defaultCommodityPosition      ast.CommodityPosition
	inputLen                      int
	accountPrefixes               []string // stack for nested apply account directives
	yearStack                     []yearState
	aliases                       []accountAlias
	items                         []LocalItem
	includeSites                  []IncludeSite
	checkpoints                   []ContextCheckpoint
	resolveInclude                IncludeResolver
	initialCommodityDecimalMarks  map[string]string
	// postingComments collects indented comment lines that belong to the
	// transaction being parsed: hledger applies their tags to the transaction and
	// to all of its postings.
	postingComments []ast.Comment
	// commentBelowPosting is set while the parser reads the lines below a
	// posting of a transaction, a periodic transaction or an auto posting rule,
	// where hledger reads a ; line as a posting comment.
	commentBelowPosting bool
	// prevEnd is where the token before the current one ends, prevPos where it starts.
	prevEnd Position
	prevPos Position
	// glueSensitiveEnd is the end offset of the last amount whose text hledger
	// extends over a `[` written right against it: a bare number or an unquoted
	// commodity on the right. -1 when the last amount is not one.
	glueSensitiveEnd int
	// faulted is set while a posting is parsed when its rest cannot be read:
	// abandonPostingOnFault then drops the remainder of the line.
	faulted bool
	// inAutoPostingRule is set while parsing the postings of an auto posting
	// rule, the only place hledger accepts a `*` multiplier amount.
	inAutoPostingRule bool
}

// Parse turns journal text into an AST. The input must already use LF line
// endings — see ParseWithContext.
func Parse(input string) (*ast.Journal, []ParseError) {
	result, errs := ParseWithContext(input, Context{}, nil)
	return result.Journal, errs
}

// ParseWithContext parses journal text that carries an outer parse context.
//
// The input must use LF line endings. Positions in the returned AST are
// offsets into exactly the string passed in, and callers map them back to LSP
// positions against that same string; normalizing here would instead give the
// AST a coordinate system of its own and shift every position on a CRLF
// document. Callers normalize on the way in — textutil.NormalizeLineEndings.
func ParseWithContext(input string, initial Context, resolve IncludeResolver) (ParseResult, []ParseError) {
	context := cloneContext(initial)
	p := &Parser{
		lexer:                         NewLexerForTarget(input, context.target),
		inputLen:                      len(input),
		target:                        context.target,
		defaultYear:                   context.defaultYear,
		defaultYearDigits:             context.defaultYearDigits,
		decimalMark:                   context.decimalMark,
		decimalMarkExplicit:           context.decimalMarkExplicit,
		defaultCommodityDecimalMark:   context.defaultCommodityDecimalMark,
		defaultCommodityDecimalPlaces: context.defaultCommodityDecimalPlaces,
		defaultCommoditySymbol:        context.defaultCommoditySymbol,
		defaultCommodityPosition:      context.defaultCommodityPosition,
		commodityDecimalMarks:         context.commodityDecimalMarks,
		commodityAliases:              context.commodityAliases,
		accountPrefixes:               context.accountPrefixes,
		aliases:                       context.aliases,
		resolveInclude:                resolve,
		initialCommodityDecimalMarks:  cloneStringMap(context.commodityDecimalMarks),
	}
	p.advance()
	journal := p.parseJournal()
	return ParseResult{
		Journal:      journal,
		Items:        append([]LocalItem(nil), p.items...),
		IncludeSites: append([]IncludeSite(nil), p.includeSites...),
		Checkpoints:  append([]ContextCheckpoint(nil), p.checkpoints...),
		Exports:      p.contextExports(),
	}, p.errors
}

func (p *Parser) parseJournal() *ast.Journal {
	estimatedTx := p.inputLen / 100
	journal := &ast.Journal{
		Transactions: make([]ast.Transaction, 0, estimatedTx),
	}

	for p.current.Type != TokenEOF {
		switch p.current.Type {
		case TokenNewline:
			p.advance()
		case TokenComment:
			journal.Comments = append(journal.Comments, p.parseComment())
			p.items = append(p.items, LocalItem{Kind: LocalItemComment, Index: len(journal.Comments) - 1})
		case TokenDate:
			tx := p.parseTransaction()
			if tx != nil {
				journal.Transactions = append(journal.Transactions, *tx)
				p.items = append(p.items, LocalItem{Kind: LocalItemTransaction, Index: len(journal.Transactions) - 1})
			}
		case TokenTilde:
			ptx := p.parsePeriodicTransaction()
			if ptx != nil {
				journal.PeriodicTransactions = append(journal.PeriodicTransactions, *ptx)
				p.items = append(p.items, LocalItem{Kind: LocalItemPeriodicTransaction, Index: len(journal.PeriodicTransactions) - 1})
			}
		case TokenAutoRule:
			rule := p.parseAutoPostingRule()
			if rule != nil {
				journal.AutoPostingRules = append(journal.AutoPostingRules, *rule)
				p.items = append(p.items, LocalItem{Kind: LocalItemAutoPostingRule, Index: len(journal.AutoPostingRules) - 1})
			}
		case TokenDirective:
			dir := p.parseDirective()
			if dir != nil {
				if inc, ok := dir.(ast.Include); ok {
					journal.Includes = append(journal.Includes, inc)
					p.items = append(p.items, LocalItem{Kind: LocalItemInclude, Index: len(journal.Includes) - 1})
					site := IncludeSite{Include: inc, Context: p.context()}
					p.includeSites = append(p.includeSites, site)
					if p.resolveInclude != nil {
						p.mergeExports(p.resolveInclude(site))
					}
				} else {
					journal.Directives = append(journal.Directives, dir)
					p.items = append(p.items, LocalItem{Kind: LocalItemDirective, Index: len(journal.Directives) - 1})
				}
			}
			p.checkpoint()
		case TokenIndent:
			// Whitespace-only lines: consume indent, newline handled by next iteration
			p.advance()
			if p.current.Type != TokenNewline && p.current.Type != TokenEOF {
				p.errorCode(CodeParseUnexpected, "unexpected content: %s", p.current.Value)
				p.skipToNextLine()
			}
		default:
			if p.current.Value != "" {
				p.errorCode(CodeParseUnexpected, "unexpected content: %s", p.current.Value)
			} else {
				p.errorCode(CodeParseUnexpected, "unexpected content")
			}
			p.skipToNextLine()
		}
	}

	return journal
}

func (p *Parser) parseTransaction() *ast.Transaction {
	tx := &ast.Transaction{
		Postings: make([]ast.Posting, 0, 3),
	}
	tx.Range.Start = toASTPosition(p.current.Pos)

	date := p.parseDate()
	if date == nil {
		// A header the parser cannot read takes its whole block with it: report
		// the header once instead of one "unexpected content" per posting.
		p.skipToNextLine()
		p.skipIndentedBlock()
		return nil
	}
	tx.Date = *date

	if p.current.Type == TokenEquals {
		p.advance()
		date2 := p.parseDate()
		if date2 != nil {
			tx.Date2 = date2
		}
	}

	if p.current.Type == TokenStatus {
		tx.Status = p.parseStatus()
	}

	if p.current.Type == TokenCode {
		tx.Code = p.current.Value
		p.advance()
	}

	if p.current.Type == TokenText {
		desc := p.current.Value
		descPos := p.current.Pos
		p.advance()

		if p.current.Type == TokenPipe {
			tx.Payee = strings.TrimSpace(desc)
			tx.DescriptionRange = descRange(descPos, tx.Payee)
			p.advance()
			tx.Note = p.parseNote()
			tx.Description = tx.Payee
			if tx.Note != "" {
				tx.Description = tx.Payee + " | " + tx.Note
			}
		} else {
			tx.Description = desc
			tx.DescriptionRange = descRange(descPos, desc)
		}
	}

	if p.current.Type == TokenComment {
		tx.Comments = append(tx.Comments, p.parseComment())
	}

	if p.current.Type == TokenNewline {
		p.advance()
	}

	for p.current.Type == TokenIndent {
		p.postingComments = nil
		// A ; line below a posting is that posting's comment.
		p.commentBelowPosting = len(tx.Postings) > 0
		posting := p.parsePosting()
		if posting != nil {
			tx.Postings = append(tx.Postings, *posting)
		}
		// An indented comment line inside a transaction is a transaction
		// comment: hledger applies its tags to the transaction and to every
		// posting, so it must not be discarded.
		if len(p.postingComments) > 0 {
			tx.Comments = append(tx.Comments, p.postingComments...)
			p.postingComments = nil
		}
		if p.current.Type == TokenNewline {
			p.advance()
		}
	}
	p.commentBelowPosting = false
	p.finalizeAmountExpressions(tx)

	tx.Range.End = toASTPosition(p.current.Pos)
	return tx
}

func (p *Parser) finalizeAmountExpressions(tx *ast.Transaction) {
	if !p.target.IsV2() {
		return
	}
	precisions := make(map[string]int32)
	for i := range tx.Postings {
		posting := &tx.Postings[i]
		amount := posting.Amount
		if amount == nil {
			// A balance assignment (`b = $-3.33`) supplies the posting amount,
			// and its written precision participates in the same rounding.
			if posting.BalanceAssertion == nil {
				continue
			}
			asserted := posting.BalanceAssertion.Amount
			if precision := exactDecimalPlaces(asserted.Quantity); precision > precisions[asserted.Commodity.Symbol] {
				precisions[asserted.Commodity.Symbol] = precision
			}
			continue
		}
		for commodity, precision := range amount.ExpressionPrecisions {
			if precision > precisions[commodity] {
				precisions[commodity] = precision
			}
		}
		if amount.Calculated {
			continue
		}
		if precision := exactDecimalPlaces(amount.Quantity); precision > precisions[amount.Commodity.Symbol] {
			precisions[amount.Commodity.Symbol] = precision
		}
	}
	for i := range tx.Postings {
		roundCalculatedAmount(tx.Postings[i].Amount, precisions)
	}
}

// roundCalculatedAmount applies hledger's banker's rounding to a result of * or
// /. standalone uses the amount's own written precision, as periodic and auto
// postings do; an ordinary transaction passes the entry-wide commodity map.
func roundCalculatedAmount(amount *ast.Amount, entryPrecisions map[string]int32) {
	if amount == nil || !amount.Calculated {
		return
	}
	precision := entryPrecisions[amount.Commodity.Symbol]
	if own := amount.ExpressionPrecisions[amount.Commodity.Symbol]; own > precision {
		precision = own
	}
	amount.Quantity = amount.Unrounded.RoundBank(precision)
}

func (p *Parser) finalizeStandaloneAmountExpressions(postings []ast.Posting) {
	if !p.target.IsV2() {
		return
	}
	for i := range postings {
		roundCalculatedAmount(postings[i].Amount, nil)
	}
}

func exactDecimalPlaces(value decimal.Decimal) int32 {
	if places := -value.Exponent(); places > 0 {
		return places
	}
	return 0
}

func (p *Parser) parsePeriodicTransaction() *ast.PeriodicTransaction {
	ptx := &ast.PeriodicTransaction{
		Year:     p.partialDateYear().CalendarYear(),
		Postings: make([]ast.Posting, 0, 3),
	}
	ptx.Range.Start = toASTPosition(p.current.Pos)

	// Skip the ~ token
	p.advance()

	// Parse period expression (e.g., "monthly", "every 2 weeks")
	var periodPos Position
	if p.current.Type == TokenText {
		ptx.Period = strings.TrimSpace(p.current.Value)
		periodPos = p.current.Pos
		p.advance()
	} else {
		p.error("expected period expression after ~")
		p.skipToNextLine()
		return nil
	}

	// Parse optional status
	if p.current.Type == TokenStatus {
		ptx.Status = p.parseStatus()
	}

	// Parse optional code
	if p.current.Type == TokenCode {
		ptx.Code = p.current.Value
		p.advance()
	}

	// Parse optional description
	// Period text may include the description when separated by |
	// e.g. "~ monthly from 2024-01  Payee | note" — scanText returns
	// "monthly from 2024-01  Payee" as one token, then TokenPipe follows.
	switch p.current.Type {
	case TokenText:
		desc := p.current.Value
		descPos := p.current.Pos
		p.advance()

		if p.current.Type == TokenPipe {
			ptx.Payee = strings.TrimSpace(desc)
			ptx.DescriptionRange = descRange(descPos, ptx.Payee)
			p.advance()
			ptx.Note = p.parseNote()
			ptx.Description = ptx.Payee
			if ptx.Note != "" {
				ptx.Description = ptx.Payee + " | " + ptx.Note
			}
		} else {
			ptx.Description = desc
			ptx.DescriptionRange = descRange(descPos, desc)
		}
	case TokenPipe:
		if idx := strings.Index(ptx.Period, "  "); idx >= 0 {
			raw := ptx.Period[idx:]
			ptx.Payee = strings.TrimSpace(raw)
			leadingSpaces := len(raw) - len(strings.TrimLeft(raw, " \t"))
			payeeStart := idx + leadingSpaces
			payeePos := Position{
				Line:   periodPos.Line,
				Column: periodPos.Column + utf8.RuneCountInString(ptx.Period[:payeeStart]),
				Offset: periodPos.Offset + payeeStart,
			}
			ptx.DescriptionRange = descRange(payeePos, ptx.Payee)
			ptx.Period = strings.TrimSpace(ptx.Period[:idx])
		}
		p.advance()
		ptx.Note = p.parseNote()
		if ptx.Payee != "" {
			ptx.Description = ptx.Payee
			if ptx.Note != "" {
				ptx.Description = ptx.Payee + " | " + ptx.Note
			}
		}
	}

	// Parse optional comment
	if p.current.Type == TokenComment {
		ptx.Comments = append(ptx.Comments, p.parseComment())
	}

	// Skip newline
	if p.current.Type == TokenNewline {
		p.advance()
	}

	// Parse postings
	for p.current.Type == TokenIndent {
		p.postingComments = nil
		p.commentBelowPosting = len(ptx.Postings) > 0
		posting := p.parsePosting()
		if posting != nil {
			ptx.Postings = append(ptx.Postings, *posting)
		}
		// Indented comment lines stay with the periodic transaction, as they do
		// with an ordinary one: a ; line under a posting is its comment.
		ptx.Comments = append(ptx.Comments, p.postingComments...)
		p.postingComments = nil
		if p.current.Type == TokenNewline {
			p.advance()
		}
	}
	p.commentBelowPosting = false
	p.finalizeStandaloneAmountExpressions(ptx.Postings)

	ptx.Range.End = toASTPosition(p.current.Pos)
	return ptx
}

func (p *Parser) parseAutoPostingRule() *ast.AutoPostingRule {
	rule := &ast.AutoPostingRule{
		Postings: make([]ast.Posting, 0, 2),
	}
	rule.Range.Start = toASTPosition(p.current.Pos)

	// Skip the = token
	p.advance()

	// Parse query (everything until newline)
	var queryParts []string
	for p.current.Type != TokenNewline && p.current.Type != TokenEOF && p.current.Type != TokenComment {
		switch p.current.Type {
		case TokenText, TokenAccount, TokenNumber:
			queryParts = append(queryParts, p.current.Value)
		case TokenColon:
			queryParts = append(queryParts, ":")
		}
		p.advance()
	}

	if len(queryParts) == 0 {
		p.error("expected query expression after =")
		p.skipToNextLine()
		return nil
	}

	rule.Query = strings.Join(queryParts, "")

	// Parse optional comment
	if p.current.Type == TokenComment {
		rule.Comments = append(rule.Comments, p.parseComment())
	}

	// Skip newline
	if p.current.Type == TokenNewline {
		p.advance()
	}

	// Parse postings
	p.inAutoPostingRule = true
	defer func() { p.inAutoPostingRule = false }()
	for p.current.Type == TokenIndent {
		p.postingComments = nil
		p.commentBelowPosting = len(rule.Postings) > 0
		posting := p.parsePosting()
		if posting != nil {
			rule.Postings = append(rule.Postings, *posting)
		}
		// Indented comment lines stay with the rule: a ; line under a posting
		// is its comment.
		rule.Comments = append(rule.Comments, p.postingComments...)
		p.postingComments = nil
		if p.current.Type == TokenNewline {
			p.advance()
		}
	}
	p.commentBelowPosting = false
	p.finalizeStandaloneAmountExpressions(rule.Postings)

	rule.Range.End = toASTPosition(p.current.Pos)
	return rule
}

// isMultiplier reports whether the current `*` token is an auto posting rule
// multiplier. Like hledger, the amount must follow the `*` directly; a `*`
// followed only by spaces and an optional comment is a multiplier without an
// amount, while `* -1` is not a multiplier at all.
func (p *Parser) isMultiplier() bool {
	line, _, _ := strings.Cut(p.lexer.input[p.current.End.Offset:], "\n")
	if line != "" && line[0] != ' ' && line[0] != '\t' {
		return true
	}
	trimmed := strings.TrimLeft(line, " \t")
	return trimmed == "" || trimmed[0] == ';'
}

// partialDateYear returns the year a date written without one is read in here:
// the Y directive in force, else the current year. Only the year of the result
// is set.
func (p *Parser) partialDateYear() ast.Date {
	if p.defaultYear != 0 {
		return ast.Date{Year: p.defaultYear, YearDigits: p.defaultYearDigits}
	}
	return ast.Date{Year: defaultYearForPartialDates()}
}

func (p *Parser) parseDate() *ast.Date {
	if p.current.Type != TokenDate {
		p.error("expected date")
		return nil
	}

	value := p.current.Value
	pos := p.current.Pos
	end := p.current.End
	p.advance()

	var sep byte
	for i := 0; i < len(value); i++ {
		if value[i] == '-' || value[i] == '/' || value[i] == '.' {
			sep = value[i]
			break
		}
	}

	parts := strings.Split(value, string(sep))

	switch len(parts) {
	case 2:
		// hledger accepts a date without a year (a "smart date") and fills in
		// the current year; it does not require a Y directive.
		date := p.partialDateYear()
		month, err := strconv.Atoi(parts[0])
		if err != nil {
			p.errorCodeAt(CodeInvalidDate, pos, end, "invalid month: %s", parts[0])
			return nil
		}
		day, err := strconv.Atoi(parts[1])
		if err != nil {
			p.errorCodeAt(CodeInvalidDate, pos, end, "invalid day: %s", parts[1])
			return nil
		}
		date.Month, date.Day = month, day
		if !IsValidCalendarDate(date.CalendarYear(), month, day) {
			p.errorCodeAt(CodeInvalidDate, pos, end, "invalid date: %s", value)
			return nil
		}
		date.Range = ast.Range{Start: toASTPosition(pos), End: toASTPosition(end)}
		return &date
	case 3:
		// hledger reads a year of any length.
		year, yearDigits, ok := ast.ParseYear(parts[0])
		if !ok {
			p.errorCodeAt(CodeInvalidDate, pos, end, "invalid year: %s", parts[0])
			return nil
		}
		month, err := strconv.Atoi(parts[1])
		if err != nil {
			p.errorCodeAt(CodeInvalidDate, pos, end, "invalid month: %s", parts[1])
			return nil
		}
		day, err := strconv.Atoi(parts[2])
		if err != nil {
			p.errorCodeAt(CodeInvalidDate, pos, end, "invalid day: %s", parts[2])
			return nil
		}
		date := ast.Date{
			Year:       year,
			Month:      month,
			Day:        day,
			YearDigits: yearDigits,
			Range:      ast.Range{Start: toASTPosition(pos), End: toASTPosition(end)},
		}
		if !IsValidCalendarDate(date.CalendarYear(), month, day) {
			p.errorCodeAt(CodeInvalidDate, pos, end, "invalid date: %s", value)
			return nil
		}
		return &date
	default:
		p.errorCodeAt(CodeInvalidDate, pos, end, "invalid date format: %s", value)
		return nil
	}
}

// IsValidCalendarDate reports whether a year/month/day combination exists in the
// proleptic Gregorian calendar. hledger refuses to load a journal containing an
// impossible date such as 2024-02-31, so the parser and the analyzer's date-tag
// validation share this rule. A zero year means "no year given", which passes.
func IsValidCalendarDate(year, month, day int) bool {
	if month < 1 || month > 12 || day < 1 {
		return false
	}
	if year == 0 {
		return true
	}
	return day <= daysInMonth(year, month)
}

func daysInMonth(year, month int) int {
	switch month {
	case 1, 3, 5, 7, 8, 10, 12:
		return 31
	case 4, 6, 9, 11:
		return 30
	default:
		if year%4 == 0 && (year%100 != 0 || year%400 == 0) {
			return 29
		}
		return 28
	}
}

func (p *Parser) parseStatus() ast.Status {
	status := ast.StatusNone
	if p.current.Type == TokenStatus {
		switch p.current.Value {
		case "*":
			status = ast.StatusCleared
		case "!":
			status = ast.StatusPending
		}
		p.advance()
	}
	return status
}

// parsePosting reads one posting line. A posting whose line produced an error
// is recorded as unparsed, so the formatter leaves it as written: rebuilding it
// from a partial reading could change what hledger reads.
func (p *Parser) parsePosting() *ast.Posting {
	errorsBefore := len(p.errors)
	posting := p.parsePostingLine()
	if posting != nil && len(p.errors) > errorsBefore && posting.UnparsedTail.End.Offset <= posting.UnparsedTail.Start.Offset {
		posting.UnparsedTail = ast.Range{Start: posting.Range.Start, End: p.lineEnd(posting.Range.Start)}
	}
	return posting
}

// lineEnd returns the end of the line that holds pos, before its line break.
func (p *Parser) lineEnd(pos ast.Position) ast.Position {
	input := p.lexer.input
	start := min(pos.Offset, len(input))
	end := len(input)
	if idx := strings.IndexByte(input[start:], '\n'); idx >= 0 {
		end = start + idx
	}
	return ast.Position{
		Line:   pos.Line,
		Column: pos.Column + utf8.RuneCountInString(input[start:end]),
		Offset: end,
	}
}

func (p *Parser) parsePostingLine() *ast.Posting {
	if p.current.Type != TokenIndent {
		return nil
	}
	p.advance()

	if p.current.Type == TokenComment {
		p.postingComments = append(p.postingComments, p.parseComment())
		return nil
	}

	if p.current.Type == TokenNewline || p.current.Type == TokenEOF {
		return nil
	}

	posting := &ast.Posting{}
	posting.Range.Start = toASTPosition(p.current.Pos)

	if p.current.Type == TokenStatus {
		posting.Status = p.parseStatus()
	}

	var closingToken TokenType
	switch p.current.Type {
	case TokenLBracket:
		posting.Virtual = ast.VirtualBalanced
		closingToken = TokenRBracket
		p.advance()
	case TokenLParen:
		posting.Virtual = ast.VirtualUnbalanced
		closingToken = TokenRParen
		p.advance()
	}

	if p.current.Type != TokenAccount {
		p.errorCode(CodeExpectedAccount, "expected account name")
		p.skipToNextLine()
		return nil
	}

	accountToken := p.current
	originalName := accountToken.Value
	p.validateAccountName(originalName, false, accountToken.Pos, accountToken.End)
	resolvedName := p.resolveAccountName(originalName)

	posting.Account = ast.Account{
		Name:         originalName,
		ResolvedName: resolvedName,
		Range:        ast.Range{Start: toASTPosition(accountToken.Pos), End: toASTPosition(accountToken.End)},
	}
	if p.target == target.V201 {
		if name, ok := ParseLotSubaccount(resolvedName); ok && name.Cost != "" {
			posting.LotSubaccountCost, _ = p.parseLotCostText(name.Cost)
		}
	}
	p.advance()

	if closingToken != 0 && p.current.Type == closingToken {
		p.advance()
	}

	if p.inAutoPostingRule && p.current.Type == TokenStatus && p.current.Value == "*" && p.isMultiplier() {
		posting.Multiplier = true
		p.advance()
	}

	parenthesizedAmount := p.target.IsV2() && p.current.Pos.Offset < len(p.lexer.input) && p.lexer.input[p.current.Pos.Offset] == '('
	if isCommodityToken(p.current.Type) || p.current.Type == TokenNumber || p.current.Type == TokenSign || parenthesizedAmount {
		amount, err := p.parseAmountOrExpression()
		if err != nil {
			p.error("%s", err)
		}
		if amount != nil && posting.Multiplier && amount.RawExpression != "" {
			p.error("an auto posting multiplier needs a plain amount, not an amount expression")
			amount = nil
		}
		if amount == nil {
			p.faulted = true
		} else {
			posting.Amount = amount
		}
		if p.abandonPostingOnFault(posting) {
			return posting
		}
	}

	// Lot annotations and costs belong to an amount; without one hledger reads
	// them as unexpected content.
	if posting.Amount != nil {
		p.parseLotAnnotations(posting)
		if p.abandonPostingOnFault(posting) {
			return posting
		}
	}

	if p.current.Type == TokenEquals || p.current.Type == TokenDoubleEquals ||
		p.current.Type == TokenEqualsStar || p.current.Type == TokenDoubleEqualsStar {
		posting.BalanceAssertion = p.parseBalanceAssertion()
		if p.abandonPostingOnFault(posting) {
			return posting
		}
	}

	if p.current.Type == TokenComment {
		posting.Comment = p.current.Value
		posting.CommentRange = ast.Range{Start: toASTPosition(p.current.Pos), End: toASTPosition(p.current.End)}
		posting.Tags = parseTags(p.current.Value, p.current.Pos, true)
		p.advance()
	}

	// Text the posting grammar does not cover (for example the `:=` balance
	// assignment, which hledger 1.52 rejects) is reported and recorded so the
	// formatter can leave the line alone instead of rewriting it and losing the
	// text. Skipping to the next line keeps the rest of the transaction intact.
	if p.current.Type != TokenNewline && p.current.Type != TokenEOF && p.current.Type != TokenIndent {
		posting.UnparsedTail = ast.Range{
			Start: toASTPosition(p.current.Pos),
			End:   toASTPosition(p.current.End),
		}
		p.errorCode(CodeParseUnexpected, "unexpected content: %s", p.current.Value)
		p.skipToNextLine()
	}

	posting.Range.End = toASTPosition(p.current.Pos)
	return posting
}

func (p *Parser) parseAmountOrExpression() (*ast.Amount, error) {
	start := p.current.Pos.Offset
	if p.target.IsV2() {
		line := expressionHead(p.lexer.input[start:])
		if symbol, found := unspacedCommoditySlash(line); found {
			return nil, fmt.Errorf("this / is read as part of the commodity symbol %s; to divide, write a space before it", symbol)
		}
		parenthesized := start < len(p.lexer.input) && p.lexer.input[start] == '('
		amount, end, hasExpression, err := p.parseAmountExpression(start)
		if err != nil {
			if parenthesized || hasExpression {
				return nil, err
			}
			amount = p.parseAmount()
			if problem := commoditySlashProblem(amount); problem != nil {
				return nil, problem
			}
			return amount, nil
		}
		if hasExpression || parenthesized {
			p.seekTo(end)
			return amount, nil
		}
		if problem := commoditySlashProblem(amount); problem != nil {
			return nil, problem
		}
	}
	return p.parseAmount(), nil
}

// expressionHead is the part of a posting line that belongs to the amount:
// comments cannot contain a division typo, and a quoted commodity may contain a
// semicolon.
func expressionHead(input string) string {
	quoted := false
	for i := 0; i < len(input); i++ {
		switch input[i] {
		case '\n':
			return input[:i]
		case '"':
			quoted = !quoted
		case ';':
			if !quoted {
				return input[:i]
			}
		}
	}
	return input
}

// unspacedCommoditySlash reports the commodity prefix when a slash directly
// follows a word commodity and a digit follows the slash. hledger reads that
// slash as part of the symbol, so `10 EUR/4` is not division.
func unspacedCommoditySlash(text string) (string, bool) {
	for i := 0; i < len(text); i++ {
		if text[i] != '/' || i == 0 || i+1 >= len(text) || text[i+1] < '0' || text[i+1] > '9' {
			continue
		}
		previous := text[i-1]
		if previous == ' ' || previous == '\t' || previous >= '0' && previous <= '9' || previous == ')' || previous == '"' {
			continue
		}
		wordStart := i
		for wordStart > 0 && text[wordStart-1] != ' ' && text[wordStart-1] != '\t' {
			wordStart--
		}
		word := text[wordStart:i]
		if word == "" || strings.IndexFunc(word, func(r rune) bool {
			return !unicode.IsLetter(r) && r != '_'
		}) >= 0 {
			continue
		}
		return word + "/", true
	}
	return "", false
}

// commoditySlashProblem catches hledger's common division typo: without a
// space, the slash is part of a commodity symbol rather than an operator.
func commoditySlashProblem(amount *ast.Amount) error {
	if amount == nil {
		return nil
	}
	commodity := amount.Commodity
	if commodity.Quoted || commodity.Symbol == "" {
		return nil
	}
	slash := strings.IndexByte(commodity.Symbol, '/')
	if slash < 0 || slash+1 >= len(commodity.Symbol) || commodity.Symbol[slash+1] < '0' || commodity.Symbol[slash+1] > '9' {
		return nil
	}
	return fmt.Errorf("this / is read as part of the commodity symbol %s; to divide, write a space before it", commodity.Symbol[:slash+1])
}

func (p *Parser) parseAmount() *ast.Amount {
	amount := &ast.Amount{}
	amount.Range.Start = toASTPosition(p.current.Pos)

	// Two signs cancel out: hledger reads "-EUR -5" as EUR 5.
	negative := false
	signBeforeCommodity := false
	signs := 0
	if p.current.Type == TokenSign {
		negative = p.current.Value == "-"
		signBeforeCommodity = true
		signs++
		p.advance()
	}

	if isCommodityToken(p.current.Type) {
		if p.unterminatedQuote() {
			return p.failUnterminatedQuote()
		}
		amount.Commodity = ast.Commodity{
			Symbol:   p.current.Value,
			Quoted:   p.current.Type == TokenQuotedCommodity,
			Position: ast.CommodityLeft,
			Range: ast.Range{
				Start: toASTPosition(p.current.Pos),
				End:   toASTPosition(p.current.End),
			},
		}
		if signBeforeCommodity {
			amount.SignBeforeCommodity = true
		}
		p.advance()
	} else if signs > 0 && p.current.Type == TokenSign {
		p.error("expected number")
		p.skipToNextLine()
		return nil
	}

	if p.current.Type == TokenSign {
		negative = negative != (p.current.Value == "-")
		p.advance()
	}

	if p.current.Type != TokenNumber {
		p.error("expected number")
		p.skipToNextLine()
		return nil
	}

	rawNumberStr := p.current.Value
	if negative {
		rawNumberStr = "-" + rawNumberStr
	}
	amount.RawQuantity = rawNumberStr
	rawTokenValue := p.current.Value
	numberPos, numberEnd := p.current.Pos, p.current.End
	p.advance()

	if amount.Commodity.Symbol == "" {
		isCommodity := isCommodityToken(p.current.Type) ||
			(p.current.Type == TokenText && isValidCommodityText(p.current.Value))
		if isCommodity {
			if p.unterminatedQuote() {
				return p.failUnterminatedQuote()
			}
			amount.Commodity = ast.Commodity{
				Symbol:   p.current.Value,
				Quoted:   p.current.Type == TokenQuotedCommodity,
				Position: ast.CommodityRight,
				Range: ast.Range{
					Start: toASTPosition(p.current.Pos),
					End:   toASTPosition(p.current.End),
				},
			}
			quoted := amount.Commodity.Quoted
			end := p.current.End
			p.advance()
			// hledger reads a `(...)` written right against an unquoted commodity
			// as part of its symbol, so `Y(n)` is one commodity, not `Y` and a note.
			for !quoted && p.current.Type == TokenCode && p.current.Pos.Offset == end.Offset {
				if !isSymbolText(p.current.Value) || p.unterminatedCode() {
					p.error("a note must be separated from the commodity by a space")
					p.skipToNextLine()
					return nil
				}
				amount.Commodity.Symbol += p.lexer.input[p.current.Pos.Offset:p.current.End.Offset]
				amount.Commodity.Range.End = toASTPosition(p.current.End)
				end = p.current.End
				p.advance()
			}
		} else if p.defaultCommoditySymbol != "" {
			// hledger reads a bare number as the default commodity set by the
			// D directive. Keep Inferred so the amount can still be rendered
			// the way it was written.
			amount.Commodity = ast.Commodity{
				Symbol:   p.defaultCommoditySymbol,
				Inferred: true,
				Position: p.defaultCommodityPosition,
			}
		}
	}

	amount.Commodity = p.canonicalCommodity(amount.Commodity)
	numberStr := strings.ReplaceAll(rawNumberStr, " ", "")
	if p.target.IsV2() {
		numberStr = strings.NewReplacer("_", "", "'", "").Replace(numberStr)
	}
	// A bare number is read with the D directive's number format, not with the
	// style of the commodity it inherits: `D 1.000,00 RUB` makes `1.234` mean
	// 1234 even when `commodity 1,000.00 RUB` declares a different style for
	// explicitly written RUB amounts (hledger 1.52.4).
	//
	// A declared decimal mark only settles a number that could be read either
	// way. `1.234,50` and `1 500,50` say which mark they use, and hledger takes
	// them at their word whatever the commodity declares.
	amount.DecimalMark = p.resolveDecimalMark(amount.Commodity.WrittenSymbol())
	if amount.Commodity.Inferred {
		amount.SymbolDecimalMark = p.resolveDecimalMark(amount.Commodity.Symbol)
	}
	mark := ""
	if isAmbiguousNumber(rawTokenValue) {
		mark = amount.DecimalMark
	}
	if p.target.IsV2() && p.decimalMarkExplicit {
		if strings.Count(rawTokenValue, p.decimalMark) > 1 {
			p.errorAt(numberPos, numberEnd, "decimal mark is declared to be '%s', so it can appear only once", p.decimalMark)
			return nil
		}
		mantissa := rawTokenValue
		if i := strings.IndexAny(mantissa, "eE"); i >= 0 {
			mantissa = mantissa[:i]
		}
		if actual := numberDecimalMark(mantissa, p.decimalMark); actual != "" && actual != p.decimalMark {
			p.errorAt(numberPos, numberEnd, "decimal mark is declared to be '%s', but this number's decimal mark is '%s'", p.decimalMark, actual)
			return nil
		}
	}
	if strings.HasPrefix(rawTokenValue, ".") || strings.HasPrefix(rawTokenValue, ",") {
		// A number without an integer part takes the mark it starts with, even
		// under a decimal-mark directive that names the other one.
		if !isLeadingDecimalNumber(rawTokenValue) {
			p.errorAt(numberPos, numberEnd, "invalid number: %s", rawTokenValue)
			return nil
		}
		mark = rawTokenValue[:1]
	}
	if at := invalidSeparatorAt(rawTokenValue); at >= 0 {
		// Normalizing would drop the stray separator and read 1,000.00. as
		// 100000, which formatting would then write back.
		p.errorAt(advancePosition(numberPos, rawTokenValue[:at]), numberEnd, invalidSeparatorMessage)
		return nil
	}
	numberStr = normalizeNumber(numberStr, mark)
	amount.QuantityRange = ast.Range{Start: toASTPosition(numberPos), End: toASTPosition(numberEnd)}
	amount.IntegerLen = integerLen(rawTokenValue, numberStr)

	if hasExponent(rawTokenValue) && (hasDigitGroupSeparator(rawTokenValue, numberStr) || (p.target.IsV2() && strings.ContainsAny(rawTokenValue, "_'"))) {
		p.errorAt(numberPos, numberEnd, "invalid number: digit separators and exponents may not be used together")
		return nil
	}

	qty, err := decimal.NewFromString(numberStr)
	if err != nil {
		p.errorAt(numberPos, numberEnd, "invalid number: %s", rawTokenValue)
		return nil
	}
	amount.Quantity = qty

	amount.Range.End = toASTPosition(p.current.Pos)
	p.glueSensitiveEnd = -1
	if amount.Commodity.Inferred || amount.Commodity.Symbol == "" ||
		(amount.Commodity.Position == ast.CommodityRight && !amount.Commodity.Quoted) {
		p.glueSensitiveEnd = p.prevEnd.Offset
	}
	return amount
}

// isSymbolText reports whether text can be part of an unquoted commodity symbol,
// which hledger ends at digits, signs, `.`, `@`, `*`, `;`, `=`, braces, quotes
// and whitespace.
func isSymbolText(text string) bool {
	return !strings.ContainsAny(text, "0123456789-+.@*;= \t\"{}")
}

// unterminatedCode reports whether the current `(` note lacks its `)`.
func (p *Parser) unterminatedCode() bool {
	end := p.current.End.Offset
	return end-p.current.Pos.Offset < 2 || p.lexer.input[end-1] != ')'
}

// unterminatedQuote reports whether the current quoted commodity lacks its
// closing quote, which happens at a line break or at a `;`.
func (p *Parser) unterminatedQuote() bool {
	if p.current.Type != TokenQuotedCommodity {
		return false
	}
	end := p.current.End.Offset
	return end-p.current.Pos.Offset < 2 || p.lexer.input[end-1] != '"'
}

func (p *Parser) failUnterminatedQuote() *ast.Amount {
	p.error("expected a closing quote after the commodity")
	p.skipToNextLine()
	return nil
}

func (p *Parser) parseCost() *ast.Cost {
	cost := &ast.Cost{}
	cost.Range.Start = toASTPosition(p.current.Pos)

	if p.current.Type == TokenAtAt {
		cost.IsTotal = true
	}
	p.advance()
	if p.target == target.V201 && isEqualsToken(p.current.Type) {
		pos := p.current.Pos
		end := Position{Line: pos.Line, Column: pos.Column + 1, Offset: pos.Offset + 1}
		p.errorCodeAt(CodeParseUnexpected, pos, end, fixatedCostUnsupportedMessage)
		p.faulted = true
		return nil
	}

	amount, err := p.parseAmountOrExpression()
	if err != nil {
		p.error("%s", err)
	}
	if amount == nil {
		p.faulted = true
		return nil
	}
	cost.Amount = *amount
	cost.Range.End = toASTPosition(p.current.Pos)
	return cost
}

func isEqualsToken(t TokenType) bool {
	switch t {
	case TokenEquals, TokenDoubleEquals, TokenEqualsStar, TokenDoubleEqualsStar:
		return true
	default:
		return false
	}
}

// parseLotDate reads `[DATE]` and reports whether it was a closed date.
func (p *Parser) parseLotDate(lot *ast.LotPrice) bool {
	open := p.current
	p.advance() // consume [

	switch p.current.Type {
	case TokenDate:
		lot.Date = p.current.Value
		lot.Range.End = toASTPosition(p.current.End)
		p.advance()
	case TokenNumber:
		date := p.current.Value
		p.advance()
		for p.current.Type == TokenSign || p.current.Type == TokenNumber {
			date += p.current.Value
			p.advance()
		}
		lot.Date = date
		lot.Range.End = toASTPosition(p.current.Pos)
	default:
		p.annotationFault(open, "expected a date after [")
		return false
	}

	if p.current.Type != TokenRBracket {
		p.annotationFault(open, "expected ] to close the lot date")
		return false
	}
	lot.Range.End = toASTPosition(p.current.End)
	p.advance()
	return true
}

// parseLotPriceInto reads `{...}` or `{{...}}` and reports whether it was closed
// by the matching brace. The braces hold one amount, in hledger's own syntax:
// a quoted text is the commodity of that amount, not a label.
func (p *Parser) parseLotPriceInto(lot *ast.LotPrice) bool {
	open := p.current
	lot.Braces = true
	if p.current.Type == TokenDoubleLBrace {
		lot.IsTotal = true
	}

	// hledger 2 consolidates the date, label and cost in one brace, for example
	// {2026-01-15, "lot A", $50}. It is read from the raw text because commas
	// may belong to a decimal or a digit group in the cost.
	contentStart := open.End.Offset
	contentEnd, after, ok := findLotBraceClose(p.lexer.input, contentStart, lot.IsTotal)
	if !ok {
		closing := "}"
		if lot.IsTotal {
			closing = "}}"
		}
		p.annotationFault(open, "expected %s to close the lot cost", closing)
		return false
	}
	inner := strings.TrimSpace(p.lexer.input[contentStart:contentEnd])
	if p.target == target.V201 && strings.HasPrefix(inner, "=") {
		eqOffset := contentStart + strings.Index(p.lexer.input[contentStart:contentEnd], "=")
		pos := p.lexer.positionAt(eqOffset)
		end := Position{Line: pos.Line, Column: pos.Column + 1, Offset: pos.Offset + 1}
		p.errorCodeAt(CodeParseUnexpected, pos, end, fixatedCostUnsupportedMessage)
		p.faulted = true
		return false
	}
	if p.target.IsV2() && looksConsolidatedLot(inner) {
		name, valid := splitLotName(inner)
		if !valid {
			p.errorAt(open.Pos, p.lexer.positionAt(after), "invalid lot name: %s", inner)
			p.faulted = true
			return false
		}
		lot.Consolidated = true
		lot.Date = name.Date
		lot.Label = name.Label
		if name.Cost != "" {
			cost, costOK := p.parseLotCostText(name.Cost)
			if !costOK {
				p.errorAt(open.Pos, p.lexer.positionAt(after), "invalid lot cost: %s", name.Cost)
				p.faulted = true
				return false
			}
			lot.Cost = cost
		}
		p.seekTo(after)
		lot.Range.End = toASTPosition(p.lexer.positionAt(after))
		return true
	}

	p.advance()
	closingToken := TokenRBrace
	closing := "}"
	if lot.IsTotal {
		closingToken = TokenDoubleRBrace
		closing = "}}"
	}

	// hledger allows a fixed lot cost, written as {=PRICE} or {{=PRICE}}: the
	// explicit `=` means the amount states the whole lot cost rather than a
	// per-unit price.
	if p.current.Type == TokenEquals {
		lot.Fixed = true
		p.advance()
	}

	if p.current.Type != closingToken &&
		(isCommodityToken(p.current.Type) || p.current.Type == TokenNumber || p.current.Type == TokenSign) {
		amount := p.parseAmount()
		if amount == nil {
			p.faulted = true
			return false
		}
		lot.Cost = amount
	}

	if p.current.Type != closingToken {
		p.annotationFault(open, "expected %s to close the lot cost", closing)
		return false
	}
	lot.Range.End = toASTPosition(p.current.End)
	p.advance()
	return true
}

func (p *Parser) parseBalanceAssertion() *ast.BalanceAssertion {
	ba := &ast.BalanceAssertion{}
	ba.Range.Start = toASTPosition(p.current.Pos)

	switch p.current.Type {
	case TokenDoubleEquals:
		ba.IsStrict = true
	case TokenEqualsStar:
		ba.IsInclusive = true
	case TokenDoubleEqualsStar:
		ba.IsStrict = true
		ba.IsInclusive = true
	}
	p.advance()

	amount := p.parseAmount()
	if amount == nil {
		p.faulted = true
		return nil
	}
	ba.Amount = *amount
	// hledger allows only a cost after an asserted amount; lot annotations
	// there are left to the caller to report as unexpected content.
	if p.current.Type == TokenAt || p.current.Type == TokenAtAt {
		ba.Cost = p.parseCost()
	}
	ba.Range.End = toASTPosition(p.current.Pos)
	return ba
}

// gluedToCommodity reports whether the current `[` follows, without a space, an
// amount that hledger reads on into the bracket: a bare number or a commodity on
// the right that is not quoted. After a commodity on the left, a closing quote or
// a closing `}` `)` `]` the bracket starts a lot date.
func (p *Parser) gluedToCommodity() bool {
	end := p.prevEnd.Offset
	return end == p.current.Pos.Offset && end == p.glueSensitiveEnd
}

// parseLotAnnotations reads the cost and lot annotations that follow a posting
// amount, in any order. hledger takes each of them at most once, so a repeat
// ends the loop with an annotation fault instead of being merged into the first.
func (p *Parser) parseLotAnnotations(posting *ast.Posting) {
	var seenLotCost, seenDate, seenNote, seenCost bool
	ensureLot := func() *ast.LotPrice {
		if posting.LotPrice == nil {
			posting.LotPrice = &ast.LotPrice{}
			posting.LotPrice.Range.Start = toASTPosition(p.current.Pos)
		}
		return posting.LotPrice
	}
	for !p.faulted {
		start := p.current
		switch p.current.Type {
		case TokenLBrace, TokenDoubleLBrace:
			if seenLotCost {
				p.annotationFault(start, "only one lot cost ({...}) is allowed per amount")
				return
			}
			seenLotCost = true
			if !p.parseLotPriceInto(ensureLot()) {
				return
			}
		case TokenLBracket:
			if seenDate {
				p.annotationFault(start, "only one lot date ([...]) is allowed per amount")
				return
			}
			seenDate = true
			if p.gluedToCommodity() {
				p.annotationFault(start, "expected a space before the lot date")
				return
			}
			if !p.parseLotDate(ensureLot()) {
				return
			}
		case TokenCode:
			if seenNote {
				p.annotationFault(start, "only one lot note ((...)) is allowed per amount")
				return
			}
			seenNote = true
			if p.unterminatedCode() {
				p.annotationFault(start, "expected ) to close the lot note")
				return
			}
			lot := ensureLot()
			lot.Label = p.current.Value
			lot.Noted = true
			lot.Range.End = toASTPosition(p.current.End)
			p.advance()
		case TokenAt, TokenAtAt:
			if seenCost {
				p.annotationFault(start, "only one cost (@ or @@) is allowed per amount")
				return
			}
			seenCost = true
			posting.Cost = p.parseCost()
		default:
			return
		}
	}
}

// annotationFault reports text in the annotation area that hledger rejects and
// marks the posting as unreadable, so it is left as written instead of being
// rebuilt without the text. The error spans from the start of the annotation to
// the offending token, and never past the end of the line.
func (p *Parser) annotationFault(from Token, format string, args ...any) {
	end := p.current.End
	if p.current.Type == TokenNewline || p.current.Type == TokenEOF {
		end = p.current.Pos
	}
	p.errorCodeAt(CodeParseUnexpected, from.Pos, end, format, args...)
	p.faulted = true
}

// abandonPostingOnFault finishes a posting that could not be read to its end:
// what is left of the line is skipped, unless an earlier error already skipped
// it. It reports whether the posting was abandoned.
func (p *Parser) abandonPostingOnFault(posting *ast.Posting) bool {
	if !p.faulted {
		return false
	}
	p.faulted = false
	if p.current.Pos.Line > posting.Range.Start.Line {
		posting.Range.End = p.lineEnd(posting.Range.Start)
		return true
	}
	posting.Range.End = toASTPosition(p.current.Pos)
	p.skipToNextLine()
	return true
}

func (p *Parser) parseDirective() ast.Directive {
	directive := p.current.Value
	pos := p.current.Pos
	p.advance()

	switch directive {
	case "account":
		return p.parseAccountDirective(pos)
	case "commodity":
		return p.parseCommodityDirective(pos)
	case "include":
		return p.parseIncludeDirective(pos)
	case "P":
		return p.parsePriceDirective(pos)
	case "Y", "year":
		return p.parseYearDirective(pos)
	case "D":
		return p.parseDefaultCommodityDirective(pos)
	case "decimal-mark":
		return p.parseDecimalMarkDirective(pos)
	case "payee":
		return p.parsePayeeDirective(pos)
	case "tag":
		return p.parseTagDirective(pos)
	case "alias":
		return p.parseAliasDirective(pos)
	case "apply":
		return p.parseApplyDirective(pos)
	case "assert":
		return p.parseAssertDirective(pos)
	case "comment":
		return p.parseCommentBlock(pos)
	case "end":
		return p.parseEndDirective(pos)
	default:
		p.skipToNextLine()
		return nil
	}
}

func (p *Parser) parseAccountDirective(startPos Position) ast.Directive {
	if p.current.Type != TokenAccount && p.current.Type != TokenText {
		p.errorCode(CodeExpectedAccount, "expected account name")
		p.skipToNextLine()
		return nil
	}

	accountName := p.current.Value
	accountPos := p.current.Pos
	p.advance()

	if p.current.Type == TokenText {
		accountName += " " + p.current.Value
		p.advance()
	}
	accountEnd := p.current.Pos
	p.validateAccountName(accountName, false, accountPos, accountEnd)

	dir := ast.AccountDirective{
		Account: ast.Account{
			Name:         accountName,
			ResolvedName: p.resolveAccountName(accountName),
			Range:        ast.Range{Start: toASTPosition(accountPos)},
		},
		Range: ast.Range{Start: toASTPosition(startPos)},
	}

	if p.current.Type == TokenComment {
		dir.Comment = p.current.Value
		dir.Tags = parseTags(p.current.Value, p.current.Pos, false)
		p.advance()
	}

	for p.current.Type != TokenNewline && p.current.Type != TokenEOF {
		p.advance()
	}

	lines := p.parseSubdirectiveLines()
	dir.Subdirs = make(map[string]string, len(lines))
	for _, line := range lines {
		dir.Subdirs[line.name] = line.value
	}
	if p.target.IsV2() {
		for _, tag := range dir.Tags {
			if tag.Name == "alias" {
				p.addAccountAlias(accountName, tag.Value, tag.Range.Start, tag.Range.End)
			}
		}
		for _, line := range lines {
			if line.name == "alias" {
				p.addAccountAlias(accountName, line.value, toASTPosition(line.namePos), toASTPosition(line.valueEnd))
			}
		}
	}
	dir.Range.End = toASTPosition(p.current.Pos)

	return dir
}

func (p *Parser) addAccountAlias(account, alias string, start, end ast.Position) {
	alias = strings.TrimSpace(alias)
	if alias == "" {
		p.errorCodeAt(CodeInvalidAccount, fromASTPosition(start), fromASTPosition(end), "an alias: tag on an account directive should have an account name as its value")
		return
	}
	p.aliases = append(p.aliases, accountAlias{original: alias, replacement: account})
}

func (p *Parser) parseCommodityDirective(startPos Position) ast.Directive {
	dir := ast.CommodityDirective{
		Range: ast.Range{Start: toASTPosition(startPos)},
	}

	// The written number decides the decimal mark. A `format` subdirective
	// replaces it below, and has no token of its own to report against.
	var number string
	formatPos, formatEnd := startPos, startPos

	spec := parseCommodityText(p.directiveLineText(), p.current.Pos, p.target)
	if spec.hasSymbol {
		dir.Commodity = ast.Commodity{
			Symbol: spec.symbol,
			Quoted: spec.quoted,
			Range: ast.Range{
				Start: toASTPosition(spec.symbolPos),
				End:   toASTPosition(spec.symbolEnd),
			},
		}
	}
	if spec.hasNumber {
		number, formatPos, formatEnd = spec.number, spec.numberPos, spec.numberEnd
		dir.Format = spec.format()
	}

	for p.current.Type != TokenNewline && p.current.Type != TokenEOF && p.current.Type != TokenComment {
		p.advance()
	}
	var aliases []string
	if p.current.Type == TokenComment {
		dir.Tags = parseTags(p.current.Value, p.current.Pos, false)
		if p.target.IsV2() {
			for _, tag := range dir.Tags {
				if tag.Name == "alias" {
					if alias, ok := commodityAliasName(tag.Value); ok {
						aliases = append(aliases, alias)
					}
				}
			}
		}
		p.advance()
	}

	hasInlineFormat := number != ""
	lines := p.parseSubdirectiveLines()
	dir.Subdirs = make(map[string]string, len(lines))
	for _, line := range lines {
		dir.Subdirs[line.name] = line.value
	}
	p.checkCommodityFormats(dir.Commodity.Symbol, spec.hasSymbol, hasInlineFormat, lines)

	if format, ok := dir.Subdirs["format"]; ok {
		dir.Format = format
		number = numberInFormat(format, p.target)
		formatEnd = p.current.Pos
	}
	if note, ok := dir.Subdirs["note"]; ok {
		dir.Note = note
	}
	if p.target.IsV2() {
		for _, line := range lines {
			if line.name != "alias" {
				continue
			}
			if alias, ok := commodityAliasName(line.value); ok {
				aliases = append(aliases, alias)
			}
		}
		for _, alias := range aliases {
			if dir.Commodity.Symbol != "" && alias != dir.Commodity.Symbol {
				p.commodityAliases[alias] = dir.Commodity.Symbol
			}
		}
		dir.Alias = aliases
	}

	if number != "" {
		switch {
		case invalidSeparatorAt(number) >= 0:
			p.errorAt(formatPos, formatEnd, "invalid number: %s", number)
		case dir.Commodity.Symbol == "" && hasInlineFormat && p.defaultCommodityDecimalMark != "":
			// hledger reads a number without a symbol as an amount of the D
			// directive's commodity in the D directive's style, so the style
			// declared here is D's mark on D's commodity, whatever mark the
			// number is written with. It crosses an include like any style.
			p.commodityDecimalMarks[p.defaultCommoditySymbol] = p.defaultCommodityDecimalMark
		default:
			if mark := numberDecimalMark(number, p.resolveDecimalMark(dir.Commodity.Symbol)); mark == "" {
				p.errorAt(formatPos, formatEnd, missingDecimalMarkMessage)
			} else {
				p.commodityDecimalMarks[dir.Commodity.Symbol] = mark
			}
		}
	} else if dir.Commodity.Symbol != "" && !p.target.IsV2() {
		// In hledger 1 a declaration without a format resets the style. The empty mark, rather
		// than a deleted entry, is what lets the reset leave an included file.
		p.commodityDecimalMarks[dir.Commodity.Symbol] = ""
	}

	dir.Range.End = toASTPosition(p.current.Pos)
	return dir
}

// commoditySpec is a commodity symbol and number as written after the
// commodity keyword or in a format subdirective.
type commoditySpec struct {
	symbol               string
	quoted               bool
	hasSymbol            bool
	symbolPos, symbolEnd Position
	symbolFirst          bool
	number               string
	hasNumber            bool
	numberPos, numberEnd Position
	// trailing is set when something other than a price, an assertion or a
	// comment follows the symbol and number.
	trailing bool
}

// format renders the spec the way the directive's Format field spells it: the
// symbol keeps the distance from the number it was written with.
func (c commoditySpec) format() string {
	switch {
	case !c.hasSymbol:
		return c.number
	case c.symbolFirst && c.numberPos == c.symbolEnd:
		return c.symbol + c.number
	case c.symbolFirst:
		return c.symbol + " " + c.number
	}
	return c.number + " " + c.symbol
}

// directiveLineText returns the text of the current directive line from the
// current token, up to a comment or the end of the line.
func (p *Parser) directiveLineText() string {
	if p.current.Type == TokenNewline || p.current.Type == TokenEOF || p.current.Type == TokenComment {
		return ""
	}
	rest := p.lexer.input[p.current.Pos.Offset:]
	if end := strings.IndexAny(rest, ";\n"); end >= 0 {
		rest = rest[:end]
	}
	return rest
}

// isNumberStart reports whether a number begins at text[i]: a digit, or a
// decimal point followed by a digit.
func isNumberStart(text string, i int) bool {
	if i >= len(text) {
		return false
	}
	if text[i] >= '0' && text[i] <= '9' {
		return true
	}
	return text[i] == '.' && i+1 < len(text) && text[i+1] >= '0' && text[i+1] <= '9'
}

// isSymbolRune reports whether r can be part of an unquoted commodity symbol.
// Only ASCII whitespace ends a symbol: hledger reads a symbol such as "EUR" and a
// non-breaking space after it as one symbol.
func isSymbolRune(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\r', '-', '+', '.', '@', '*', ';', '"', '{', '}', '=':
		return false
	}
	return r < '0' || r > '9'
}

// digitGroupSpace reports whether r separates digit groups inside a number. The
// set is the one hledger accepts, found by probing it: ASCII space, no-break
// space, en space, em space, punctuation space, thin space, narrow no-break
// space and medium mathematical space.
func digitGroupSpace(r rune) bool {
	switch r {
	case ' ', '\u00a0', '\u2002', '\u2003', '\u2008', '\u2009', '\u202f', '\u205f':
		return true
	}
	return false
}

// parseCommodityText reads the symbol and number of a commodity directive line
// or of a format subdirective: the symbol before or after the number, an
// optional sign, a quoted or unquoted symbol and a number that may omit its
// integer part. Anything after the symbol and number is left unread. start is
// the position of text[0].
func parseCommodityText(text string, start Position, version target.Target) commoditySpec {
	var spec commoditySpec
	at := func(i int) Position { return advancePosition(start, text[:i]) }
	skipSpaces := func(i int) int {
		for i < len(text) && (text[i] == ' ' || text[i] == '\t') {
			i++
		}
		return i
	}
	// hledger allows any Unicode space around a number but only ASCII space
	// next to a symbol written before it. A tab counts as a space.
	skipGap := func(i int) int {
		for i < len(text) {
			r, size := utf8.DecodeRuneInString(text[i:])
			if r != ' ' && r != '\t' && !unicode.Is(unicode.Zs, r) {
				break
			}
			i += size
		}
		return i
	}
	skipSign := func(i int) int {
		if i < len(text) && (text[i] == '-' || text[i] == '+') {
			return skipSpaces(i + 1)
		}
		return i
	}
	readNumber := func(i int) int {
		for i < len(text) {
			r, size := utf8.DecodeRuneInString(text[i:])
			next, _ := utf8.DecodeRuneInString(text[min(i+size, len(text)):])
			switch {
			case r >= '0' && r <= '9', r == '.', r == ',':
			case (digitGroupSpace(r) || version.IsV2() && (r == '_' || r == '\'')) && next >= '0' && next <= '9':
			case (r == 'e' || r == 'E') && i > 0 && (next >= '0' && next <= '9' || ((next == '-' || next == '+') && i+size+1 < len(text) && text[i+size+1] >= '0' && text[i+size+1] <= '9')):
				i += size
				if next == '-' || next == '+' {
					i++
				}
				continue
			default:
				return i
			}
			i += size
		}
		return i
	}
	readSymbol := func(i int) int {
		begin := i
		if i < len(text) && text[i] == '"' {
			end := strings.IndexByte(text[i+1:], '"')
			if end < 0 {
				return begin
			}
			spec.hasSymbol, spec.quoted = true, true
			spec.symbol = text[i+1 : i+1+end]
			spec.symbolPos, spec.symbolEnd = at(i), at(i+end+2)
			return i + end + 2
		}
		for i < len(text) {
			r, size := utf8.DecodeRuneInString(text[i:])
			if !isSymbolRune(r) {
				break
			}
			i += size
		}
		if i > begin {
			spec.hasSymbol = true
			spec.symbol = text[begin:i]
			spec.symbolPos, spec.symbolEnd = at(begin), at(i)
		}
		return i
	}

	i := skipSign(skipGap(0))
	if isNumberStart(text, i) {
		end := readNumber(i)
		spec.number, spec.numberPos, spec.numberEnd, spec.hasNumber = text[i:end], at(i), at(end), true
		i = readSymbol(skipGap(end))
	} else {
		spec.symbolFirst = true
		i = readSymbol(i)
		if spec.hasSymbol {
			i = skipSign(skipSpaces(i))
			if isNumberStart(text, i) {
				end := readNumber(i)
				spec.number, spec.numberPos, spec.numberEnd, spec.hasNumber = text[i:end], at(i), at(end), true
				i = end
			}
		}
	}

	rest := strings.TrimLeft(text[i:], " \t")
	spec.trailing = rest != "" && !strings.ContainsRune("@={([", rune(rest[0]))
	if spec.hasNumber && strings.HasPrefix(spec.number, ".") && !isLeadingDecimalNumber(spec.number) {
		spec.trailing = true
	}
	return spec
}

// checkCommodityFormats reports the subdirectives hledger refuses below a
// commodity directive. A directive that already carries a format on its own
// line takes no subdirectives at all, and the symbol of a format subdirective
// must be the directive's symbol.
func (p *Parser) checkCommodityFormats(symbol string, hasSymbol, hasInlineFormat bool, lines []subdirectiveLine) {
	if hasInlineFormat {
		if len(lines) > 0 {
			first := lines[0]
			p.errorAt(first.namePos, first.nameEnd,
				"subdirective %q is not allowed after a commodity directive that already has a format; write the format as a \"format\" subdirective instead",
				first.name)
		}
		return
	}
	if !hasSymbol {
		return
	}
	for _, line := range lines {
		if line.name != "format" {
			continue
		}
		spec := parseCommodityText(line.value, line.valuePos, p.target)
		if spec.trailing {
			p.errorAt(line.valuePos, line.valueEnd,
				"invalid format %q: expected a number and one commodity symbol", line.value)
			continue
		}
		if spec.symbol == symbol {
			continue
		}
		if !spec.hasSymbol {
			p.errorAt(line.valuePos, line.valueEnd,
				"format for commodity %q has no commodity symbol; it must use %q", symbol, symbol)
			continue
		}
		p.errorAt(line.valuePos, line.valueEnd,
			"commodity directive symbol %q and format directive symbol %q should be the same", symbol, spec.symbol)
	}
}

func (p *Parser) parseIncludeDirective(startPos Position) ast.Directive {
	var path strings.Builder

	for p.current.Type != TokenNewline && p.current.Type != TokenEOF && p.current.Type != TokenComment {
		path.WriteString(p.current.Value)
		p.advance()
	}

	pathStr := strings.TrimSpace(path.String())
	if pathStr == "" {
		p.errorCode(CodeMalformedInclude, "expected file path")
		p.skipToNextLine()
		return nil
	}

	inc := ast.Include{
		Path:  pathStr,
		Range: ast.Range{Start: toASTPosition(startPos)},
	}
	inc.Range.End = toASTPosition(p.current.Pos)
	p.skipToNextLine()
	return inc
}

func (p *Parser) parsePriceDirective(startPos Position) ast.Directive {
	dir := ast.PriceDirective{
		Range: ast.Range{Start: toASTPosition(startPos)},
	}

	date := p.parseDate()
	if date == nil {
		p.skipToNextLine()
		return nil
	}
	dir.Date = *date

	// hledger allows an optional clock time between the date and the commodity:
	// P 2024-01-15 09:30 EUR $1.08
	if p.current.Type == TokenTime {
		p.advance()
	}

	if isCommodityToken(p.current.Type) || p.current.Type == TokenText {
		commodityStart, commodityEnd := p.current.Pos, p.current.End
		dir.Commodity = ast.Commodity{
			Symbol: p.current.Value,
			Quoted: p.current.Type == TokenQuotedCommodity,
			Range: ast.Range{
				Start: toASTPosition(p.current.Pos),
				End:   toASTPosition(p.current.End),
			},
		}
		valid := p.current.Type == TokenQuotedCommodity || (p.current.Value != "" && isSymbolText(p.current.Value))
		p.advance()
		// hledger reads the price after at least one space, and a symbol holds
		// no digit, sign, decimal mark or other syntax character.
		if !valid || p.current.Pos.Offset == commodityEnd.Offset {
			p.errorAt(commodityStart, commodityEnd, "invalid commodity %q: a space must separate it from the price, and unless it is in double quotes it holds no digit or any of - + . @ * ; = { }", dir.Commodity.Symbol)
			p.skipToNextLine()
			return nil
		}
		dir.Commodity = p.canonicalCommodity(dir.Commodity)
	} else {
		p.errorCode(CodeExpectedCommodity, "expected commodity")
		p.skipToNextLine()
		return nil
	}

	price := p.parseAmount()
	if price == nil {
		p.skipToNextLine()
		return nil
	}
	dir.Price = *price

	dir.Range.End = toASTPosition(p.current.Pos)
	p.skipToNextLine()
	return dir
}

// subdirectiveLine is one indented line below a directive, with the positions
// diagnostics are reported against.
type subdirectiveLine struct {
	name               string
	namePos, nameEnd   Position
	value              string
	valuePos, valueEnd Position
}

func (p *Parser) parseSubdirectiveLines() []subdirectiveLine {
	var lines []subdirectiveLine

	for p.current.Type == TokenNewline {
		p.advance()

		if p.current.Type != TokenIndent {
			break
		}
		p.advance()

		if p.current.Type == TokenComment {
			p.advance()
			continue
		}

		if p.current.Type == TokenNewline || p.current.Type == TokenEOF {
			continue
		}

		if p.current.Type == TokenText {
			line := p.current.Value
			pos := p.current.Pos
			p.advance()

			name, value, _ := strings.Cut(line, " ")
			lines = append(lines, subdirectiveLine{
				name:    name,
				namePos: pos,
				nameEnd: advancePosition(pos, name),
				value:   strings.TrimSpace(value),
			})
			continue
		}

		if p.current.Type != TokenDirective {
			p.skipToNextLine()
			continue
		}
		entry := subdirectiveLine{name: p.current.Value, namePos: p.current.Pos, nameEnd: p.current.End}
		p.advance()

		var value strings.Builder
		for p.current.Type != TokenNewline && p.current.Type != TokenEOF && p.current.Type != TokenComment {
			if value.Len() == 0 {
				entry.valuePos = p.current.Pos
				entry.valueEnd = advancePosition(p.current.Pos, strings.TrimSpace(p.current.Value))
			}
			value.WriteString(p.current.Value)
			if p.current.Type == TokenNumber || isCommodityToken(p.current.Type) || p.current.Type == TokenText {
				value.WriteString(" ")
			}
			p.advance()
		}

		entry.value = strings.TrimSpace(value.String())
		lines = append(lines, entry)
	}

	return lines
}

// advancePosition returns the position after text written at pos on one line.
func advancePosition(pos Position, text string) Position {
	return Position{Line: pos.Line, Column: pos.Column + utf8.RuneCountInString(text), Offset: pos.Offset + len(text)}
}

func (p *Parser) parseDefaultCommodityDirective(startPos Position) ast.Directive {
	dir := ast.DefaultCommodityDirective{
		Range: ast.Range{Start: toASTPosition(startPos)},
	}

	var numberStr string
	numberPos, numberEnd := startPos, startPos
	// The lexer reads a number such as 1000.00. or 1000.00.00 as a date, but to
	// hledger it is still the D directive's number, valid or not. Of a dashed
	// date such as 2024-01-15 hledger reads 2024 and ignores the rest of the
	// line. A date with slashes is left alone.
	atNumber := func() bool {
		return p.current.Type == TokenNumber ||
			(p.current.Type == TokenDate && !strings.Contains(p.current.Value, "/"))
	}
	restIgnored := false
	readNumber := func() {
		numberStr, numberPos, numberEnd = p.current.Value, p.current.Pos, p.current.End
		if p.current.Type == TokenDate {
			if number, _, dashed := strings.Cut(numberStr, "-"); dashed {
				numberStr, restIgnored = number, true
			}
		}
		p.advance()
	}

	switch p.current.Type {
	case TokenCommodity, TokenQuotedCommodity:
		symbol := p.current.Value
		dir.Symbol = symbol
		p.advance()

		if atNumber() {
			readNumber()
			dir.Format = symbol + numberStr
		}
	case TokenText:
		// Word commodity before the number: `D RUB 1.000,00`, which hledger
		// reads as RUB with the directive's number format.
		symbol := p.current.Value
		p.advance()

		if atNumber() {
			readNumber()
			dir.Symbol = symbol
			dir.Format = symbol + " " + numberStr
		}
	case TokenNumber, TokenDate:
		if !atNumber() {
			break
		}
		readNumber()

		if !restIgnored && (isCommodityToken(p.current.Type) || p.current.Type == TokenText) {
			dir.Symbol = p.current.Value
			dir.Format = numberStr + " " + p.current.Value
			p.advance()
		}
	}

	// The default commodity applies to every amount written without a symbol
	// from here on — including amounts in files included later, because
	// hledger's directive state flows into an include — so record it even when
	// the decimal mark is already known. A line hledger would reject (`D RUB`, a
	// bare `D`) leaves the state alone instead of silently dropping the
	// commodity.
	//
	// A D number without a symbol, written while another D is in force, is read
	// as an amount of that D's commodity in that D's style, so it changes
	// neither the commodity nor the mark, and needs no decimal mark of its own.
	if numberStr != "" {
		if invalidSeparatorAt(numberStr) >= 0 {
			p.errorAt(numberPos, numberEnd, "invalid number: %s", numberStr)
		}
		if dir.Symbol != "" || p.defaultCommodityDecimalMark == "" {
			p.defaultCommoditySymbol = dir.Symbol
			p.defaultCommodityPosition = defaultCommodityPositionOf(dir.Format, dir.Symbol)

			if mark := numberDecimalMark(numberStr, p.resolveDecimalMark(dir.Symbol)); mark == "" {
				p.errorAt(numberPos, numberEnd, missingDecimalMarkMessage)
			} else {
				p.defaultCommodityDecimalMark = mark
				number := normalizeNumber(strings.ReplaceAll(numberStr, " ", ""), mark)
				if value, err := decimal.NewFromString(number); err == nil {
					p.defaultCommodityDecimalPlaces = exactDecimalPlaces(value)
				}
			}
		}
	}

	dir.Range.End = toASTPosition(p.current.Pos)
	p.skipToNextLine()
	return dir
}

// defaultCommodityPositionOf reports where a D directive writes its commodity
// symbol, so that bare amounts inherit the same layout: `D $1,000.00` is
// commodity-left, `D 1.000,00 RUB` is commodity-right.
func defaultCommodityPositionOf(format, symbol string) ast.CommodityPosition {
	if symbol == "" {
		return ast.CommodityLeft
	}
	symbolIdx := strings.Index(format, symbol)
	digitIdx := strings.IndexFunc(format, unicode.IsDigit)
	if symbolIdx >= 0 && digitIdx >= 0 && symbolIdx < digitIdx {
		return ast.CommodityLeft
	}
	return ast.CommodityRight
}

func (p *Parser) parseDecimalMarkDirective(startPos Position) ast.Directive {
	dir := ast.DecimalMarkDirective{
		Range: ast.Range{Start: toASTPosition(startPos)},
	}

	if p.current.Type != TokenText && !isCommodityToken(p.current.Type) {
		p.error("expected decimal mark (. or ,)")
		p.skipToNextLine()
		return nil
	}

	mark := strings.TrimSpace(p.current.Value)
	if mark != "." && mark != "," {
		p.error("decimal mark must be . or ,")
		p.skipToNextLine()
		return nil
	}

	dir.Mark = mark
	p.decimalMark = mark
	p.decimalMarkExplicit = true
	p.advance()

	dir.Range.End = toASTPosition(p.current.Pos)
	p.skipToNextLine()
	return dir
}

func (p *Parser) parsePayeeDirective(startPos Position) ast.Directive {
	dir := ast.PayeeDirective{
		Range: ast.Range{Start: toASTPosition(startPos)},
	}

	// Collect all tokens until newline to form the payee name
	var parts []string
	for p.current.Type != TokenNewline && p.current.Type != TokenEOF && p.current.Type != TokenComment {
		if p.current.Type == TokenText || p.current.Type == TokenAccount {
			parts = append(parts, p.current.Value)
		}
		p.advance()
	}

	if len(parts) == 0 {
		p.error("expected payee name")
		return nil
	}

	dir.Name = strings.Join(parts, " ")
	dir.Range.End = toASTPosition(p.current.Pos)
	return dir
}

func (p *Parser) parseTagDirective(startPos Position) ast.Directive {
	dir := ast.TagDirective{
		Range: ast.Range{Start: toASTPosition(startPos)},
	}

	if p.current.Type != TokenText && p.current.Type != TokenAccount {
		p.error("expected tag name")
		p.skipToNextLine()
		return nil
	}

	dir.Name = strings.TrimSpace(p.current.Value)
	p.advance()

	dir.Range.End = toASTPosition(p.current.Pos)
	p.skipToNextLine()
	return dir
}

func (p *Parser) parseAliasDirective(startPos Position) ast.Directive {
	dir := ast.AliasDirective{
		Range: ast.Range{Start: toASTPosition(startPos)},
	}
	if p.current.Type == TokenNewline || p.current.Type == TokenEOF {
		p.error("expected alias pattern or name")
		return nil
	}
	// hledger reads the rest of the line itself, comment marks included.
	textPos := p.current.Pos
	rest := p.lexer.input[textPos.Offset:]
	if end := strings.IndexByte(rest, '\n'); end >= 0 {
		rest = rest[:end]
	}
	alias, regexStart, regexEnd, problem := parseAliasText(rest)
	if problem != "" {
		p.errorAt(advancePosition(textPos, rest[:regexStart]), advancePosition(textPos, rest[:regexEnd]), "%s", problem)
		p.skipToNextLine()
		return nil
	}
	dir.Original, dir.Alias, dir.IsRegex = alias.original, alias.replacement, alias.regex
	p.aliases = append(p.aliases, alias)
	p.skipToNextLine()
	dir.Range.End = toASTPosition(advancePosition(textPos, rest))
	return dir
}

func (p *Parser) parseApplyDirective(_ Position) ast.Directive {
	text := strings.TrimSpace(p.directiveLineText())
	kind, value := text, ""
	if idx := strings.IndexFunc(text, unicode.IsSpace); idx >= 0 {
		kind, value = text[:idx], strings.TrimSpace(text[idx:])
	}

	switch kind {
	case "account":
		if value == "" {
			p.error("expected account prefix after 'apply account'")
			p.skipToNextLine()
			return nil
		}
		if p.target.IsV2() {
			p.validateAccountName(value, true, p.current.Pos, p.current.End)
		}
		p.accountPrefixes = append(p.accountPrefixes, strings.TrimSuffix(value, ":"))
	case "year":
		if value == "" {
			p.error("expected year after 'apply year'")
			p.skipToNextLine()
			return nil
		}
		year, digits, ok := ast.ParseYear(value)
		if !ok || year < 1 {
			p.error("invalid year: %s", value)
			p.skipToNextLine()
			return nil
		}
		if p.target.IsV2() {
			p.yearStack = append(p.yearStack, yearState{year: p.defaultYear, digits: p.defaultYearDigits})
		}
		p.defaultYear, p.defaultYearDigits = year, digits
	default:
		if p.target.IsV2() {
			p.error("hledger needs the kind of apply block here: apply account or apply year")
		} else {
			p.error("expected 'account' after 'apply'")
		}
	}

	p.skipToNextLine()
	return nil
}

func (p *Parser) parseAssertDirective(startPos Position) ast.Directive {
	rest := p.restOfLine(p.current.Pos.Offset)
	text, comment, _ := strings.Cut(rest, ";")
	text = strings.TrimSpace(text)
	if !p.target.IsV2() {
		p.skipToNextLine()
		for p.current.Type == TokenIndent {
			p.error("an indented line after an assert directive should be a skip subdirective")
			p.skipToNextLine()
		}
		return nil
	}
	dir := ast.AssertDirective{
		Comment: strings.TrimSpace(comment),
		Range:   ast.Range{Start: toASTPosition(startPos)},
	}
	kindEnd := strings.IndexAny(text, " \t")
	remainder := ""
	if kindEnd < 0 {
		dir.Kind = text
	} else {
		dir.Kind = text[:kindEnd]
		remainder = text[kindEnd:]
	}
	if dir.Kind != "none" && dir.Kind != "some" {
		p.error("assert should be followed by none or some")
		return dir
	}
	dir.Period, dir.Query, _ = splitAssertPeriodQuery(remainder)

	p.skipToNextLine()
	for p.current.Type == TokenIndent {
		p.advance()
		line := p.restOfLine(p.current.Pos.Offset)
		lineStart := p.current.Pos
		body, skipComment, _ := strings.Cut(line, ";")
		body = strings.TrimSpace(body)
		if body == "" && strings.HasPrefix(strings.TrimSpace(line), ";") {
			p.skipToNextLine()
			continue
		}
		if body != "skip" && !strings.HasPrefix(body, "skip ") {
			p.error("an indented line after an assert directive should be a skip subdirective")
			p.skipToNextLine()
			continue
		}
		dir.Skips = append(dir.Skips, ast.AssertSkip{
			Period:  strings.TrimSpace(strings.TrimPrefix(body, "skip")),
			Comment: strings.TrimSpace(skipComment),
			Range:   ast.Range{Start: toASTPosition(lineStart), End: toASTPosition(p.current.Pos)},
		})
		p.skipToNextLine()
	}
	dir.Range.End = toASTPosition(p.current.Pos)
	return dir
}

// splitAssertPeriodQuery separates the period expression from the query at the
// first run of two or more spaces that is not inside quotes. With one space the
// whole remainder is a period expression, as in hledger.
func splitAssertPeriodQuery(remainder string) (period, query string, ok bool) {
	leading := len(remainder) - len(strings.TrimLeft(remainder, " \t"))
	remainder = remainder[leading:]
	if remainder == "" {
		return "", "", leading >= 2
	}
	if leading >= 2 {
		return "", strings.TrimSpace(remainder), true
	}
	quoted := byte(0)
	for i := 0; i < len(remainder); i++ {
		c := remainder[i]
		if quoted != 0 {
			if c == quoted {
				quoted = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quoted = c
			continue
		}
		if c == ' ' && i+1 < len(remainder) && remainder[i+1] == ' ' {
			return strings.TrimSpace(remainder[:i]), strings.TrimSpace(remainder[i:]), true
		}
	}
	return strings.TrimSpace(remainder), "", false
}

func (p *Parser) restOfLine(offset int) string {
	if offset < 0 || offset >= len(p.lexer.input) {
		return ""
	}
	rest := p.lexer.input[offset:]
	if end := strings.IndexByte(rest, '\n'); end >= 0 {
		rest = rest[:end]
	}
	return rest
}

func (p *Parser) parseCommentBlock(startPos Position) ast.Directive {
	// Skip to next line after "comment"
	p.skipToNextLine()

	// Skip all tokens until we find "end comment"
	for p.current.Type != TokenEOF {
		// Check for "end" directive
		if p.current.Type == TokenDirective && p.current.Value == "end" {
			p.advance()
			// Check if the next token is "comment"
			if (p.current.Type == TokenText || p.current.Type == TokenAccount ||
				p.current.Type == TokenDirective || isCommodityToken(p.current.Type)) &&
				strings.TrimSpace(p.current.Value) == "comment" {
				// Found "end comment", skip to next line and return
				p.skipToNextLine()
				return nil
			}
		}
		// Not "end comment", keep skipping
		p.advance()
	}

	endPos := Position{Line: startPos.Line, Column: startPos.Column + len("comment"), Offset: startPos.Offset + len("comment")}
	p.errorAt(startPos, endPos, "unterminated 'comment' block (missing 'end comment')")
	return nil
}

func (p *Parser) parseEndDirective(_ Position) ast.Directive {
	text := strings.TrimSpace(p.directiveLineText())
	switch {
	case text == "comment":
		p.error("unexpected 'end comment' without matching 'comment'")
	case text == "aliases":
		p.aliases = nil
	case text == "apply" || strings.HasPrefix(text, "apply "):
		p.parseEndApply(strings.TrimSpace(strings.TrimPrefix(text, "apply")))
	case text == "":
		p.error("expected directive type after 'end'")
	default:
		p.errorCode(CodeUnknownDirective, "unknown 'end' directive type: %s", text)
	}
	p.skipToNextLine()
	return nil
}

func (p *Parser) parseEndApply(kind string) {
	switch kind {
	case "account":
		if len(p.accountPrefixes) > 0 {
			p.accountPrefixes = p.accountPrefixes[:len(p.accountPrefixes)-1]
			return
		}
		if p.target.IsV2() {
			p.error("end apply account has no matching apply account")
		}
		return
	case "year":
		if !p.target.IsV2() {
			return
		}
		if len(p.yearStack) == 0 {
			p.error("end apply year has no matching apply year")
			return
		}
		last := p.yearStack[len(p.yearStack)-1]
		p.yearStack = p.yearStack[:len(p.yearStack)-1]
		p.defaultYear, p.defaultYearDigits = last.year, last.digits
		return
	case "":
		if p.target.IsV2() {
			p.error("hledger needs the kind of apply block here: end apply account or end apply year")
			return
		}
	}
	p.error("expected 'account' after 'end apply'")
}

func (p *Parser) parseYearDirective(startPos Position) ast.Directive {
	if p.current.Type != TokenNumber {
		p.error("expected year")
		p.skipToNextLine()
		return nil
	}

	// hledger accepts a year of any length, but not year 0.
	year, yearDigits, ok := ast.ParseYear(p.current.Value)
	if !ok || year < 1 {
		p.error("invalid year: %s", p.current.Value)
		p.skipToNextLine()
		return nil
	}

	p.defaultYear, p.defaultYearDigits = year, yearDigits
	dir := ast.YearDirective{
		Year:  year,
		Range: ast.Range{Start: toASTPosition(startPos)},
	}
	p.advance()
	dir.Range.End = toASTPosition(p.current.Pos)
	p.skipToNextLine()
	return dir
}

func (p *Parser) parseNote() string {
	var parts []string
	for p.current.Type == TokenText || p.current.Type == TokenPipe {
		parts = append(parts, p.current.Value)
		p.advance()
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

func (p *Parser) parseComment() ast.Comment {
	comment := ast.Comment{
		Text: p.current.Value,
		Range: ast.Range{
			Start: toASTPosition(p.current.Pos),
			End:   toASTPosition(p.current.End),
		},
	}
	if offset := p.current.Pos.Offset; offset >= 0 && offset < len(p.lexer.input) {
		comment.Marker = p.lexer.input[offset]
	}
	comment.Tags = parseTags(p.current.Value, p.current.Pos, p.commentBelowPosting && comment.Marker == ';')
	p.advance()
	return comment
}

// parseTags returns the tags of one comment line, read as a posting comment
// when posting is set. A tag's range runs from its name to the end of its
// value, or to its colon when the value is empty.
func parseTags(text string, basePos Position, posting bool) []ast.Tag {
	position := func(at int) ast.Position {
		return ast.Position{
			Line:   basePos.Line,
			Column: basePos.Column + 1 + utf8.RuneCountInString(text[:at]),
			Offset: basePos.Offset + 1 + at,
		}
	}

	var tags []ast.Tag
	for _, tag := range scanTags(text, posting) {
		end := tag.NameStart + len(tag.Name) + 1
		if tag.Value != "" {
			end = tag.ValueEnd
		}
		tags = append(tags, ast.Tag{
			Name:  tag.Name,
			Value: tag.Value,
			Range: ast.Range{Start: position(tag.NameStart), End: position(end)},
		})
	}
	return tags
}

// CommentTag is a tag read in one line of comment text. Offsets are bytes into
// that text: the name starts at NameStart and its colon follows it, the value
// without surrounding spaces runs from ValueStart to ValueEnd.
type CommentTag struct {
	Name       string
	Value      string
	NameStart  int
	ValueStart int
	ValueEnd   int
}

// ScanCommentTags reads the tags of one comment line the way hledger 1.52 does.
// A colon ends a tag name, and the name is the last word before it, so prose
// may come before a tag and a comma glued to the word belongs to the name
// ("x,date:" is the tag "x,date"). A colon with no word right before it names
// nothing, and the scan goes on after it. A value runs to the next comma, which
// ends the tag, or to the end of the line. This is how hledger reads the comment
// of a transaction or a directive; a posting comment differs only after a colon
// that names nothing, see ScanPostingCommentTags.
func ScanCommentTags(text string) []CommentTag {
	return scanTags(text, false)
}

// ScanPostingCommentTags reads the tags of a posting comment: the comment on a
// posting line or a ; line below a posting. hledger reads it like any comment,
// except that after a colon that names nothing it skips the spaces and one
// comma, so "; :,date:2024-01-19" dates the posting.
func ScanPostingCommentTags(text string) []CommentTag {
	return scanTags(text, true)
}

func scanTags(text string, posting bool) []CommentTag {
	var tags []CommentTag
	from := 0
	for {
		colon := strings.IndexByte(text[from:], ':')
		if colon < 0 {
			return tags
		}
		colon += from

		nameStart := from
		if space := strings.LastIndexFunc(text[from:colon], isHledgerSpace); space >= 0 {
			_, size := utf8.DecodeRuneInString(text[from+space:])
			nameStart = from + space + size
		}
		if nameStart == colon {
			from = colon + 1
			if posting {
				from = len(text) - len(strings.TrimLeftFunc(text[from:], isHledgerSpace))
				if strings.HasPrefix(text[from:], ",") {
					from++
				}
			}
			continue
		}

		valueEnd := len(text)
		if comma := strings.IndexByte(text[colon+1:], ','); comma >= 0 {
			valueEnd = colon + 1 + comma
		}
		raw := text[colon+1 : valueEnd]
		value := ExtractTagValue(raw)
		valueStart := valueEnd - len(strings.TrimLeftFunc(raw, isHledgerSpace))
		tags = append(tags, CommentTag{
			Name:       text[nameStart:colon],
			Value:      value,
			NameStart:  nameStart,
			ValueStart: valueStart,
			ValueEnd:   valueStart + len(value),
		})

		if valueEnd == len(text) {
			return tags
		}
		from = valueEnd + 1
	}
}

// ExtractTagValue extracts a tag value from raw text after the colon.
// Per hledger, a tag value runs until the next comma or end of line, so
// internal whitespace (including 2+ consecutive spaces) is part of the
// value. Comma splitting happens in the callers; here only surrounding
// whitespace is trimmed.
func ExtractTagValue(raw string) string {
	return strings.TrimFunc(raw, isHledgerSpace)
}

// isHledgerSpace reports whether hledger counts r as a space between words of a
// comment (Haskell's isSpace): the ASCII spaces and the Unicode space
// separators, such as the no-break and the ideographic space. Line and
// paragraph separators and U+0085 are not spaces there.
func isHledgerSpace(r rune) bool {
	return r >= '\t' && r <= '\r' || unicode.Is(unicode.Zs, r)
}

func (p *Parser) advance() {
	p.prevEnd = p.current.End
	p.prevPos = p.current.Pos
	p.current = p.lexer.Next()
}

// seekTo continues after raw text consumed by the amount-expression parser.
func (p *Parser) seekTo(offset int) {
	p.prevEnd = p.lexer.positionAt(offset)
	p.prevPos = p.current.Pos
	p.lexer.seekTo(offset)
	p.current = p.lexer.Next()
	p.glueSensitiveEnd = -1
}

func (p *Parser) getAccountPrefix() string {
	if len(p.accountPrefixes) == 0 {
		return ""
	}
	return strings.Join(p.accountPrefixes, ":")
}

// validateAccountName reports the account names hledger 2 refuses: empty parts
// from leading, trailing or repeated separators, and malformed final lot
// subaccounts. apply account may carry one trailing colon.
func (p *Parser) canonicalCommodity(commodity ast.Commodity) ast.Commodity {
	if !p.target.IsV2() || commodity.Symbol == "" {
		return commodity
	}
	if canonical, ok := p.commodityAliases[commodity.Symbol]; ok {
		commodity.Alias = commodity.Symbol
		commodity.Symbol = canonical
	}
	return commodity
}

// commodityAliasName reads one alias: tag value. Quantity aliases need exact
// conversion and are left for the lot/gain stage.
func commodityAliasName(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if len(value) >= 2 && strings.HasPrefix(value, `"`) && strings.HasSuffix(value, `"`) {
		return value[1 : len(value)-1], true
	}
	if value == "" || strings.IndexFunc(value, unicode.IsSpace) >= 0 {
		return "", false
	}
	return value, true
}

func (p *Parser) validateAccountName(name string, allowTrailingColon bool, start, end Position) {
	if !p.target.IsV2() {
		return
	}
	checked := name
	if allowTrailingColon {
		checked = strings.TrimSuffix(checked, ":")
	}
	if accountNameHasEmptyPart(checked) {
		p.errorCodeAt(CodeInvalidAccount, start, end, "account name %q has an empty part", name)
		return
	}
	if problem, invalid := p.lotSubaccountProblem(name); invalid {
		p.errorCodeAt(CodeInvalidAccount, start, end, "%s", problem)
	}
}

func accountNameHasEmptyPart(name string) bool {
	return name == "" || strings.HasPrefix(name, ":") || strings.HasSuffix(name, ":") || strings.Contains(name, "::")
}

// lotSubaccountProblem checks a final `{...}` account component. The lot name
// parts hledger accepts are DATE, "LABEL" and COST, in that order; the date and
// cost are required.
func (p *Parser) lotSubaccountProblem(name string) (string, bool) {
	leaf := name
	if idx := strings.LastIndexByte(name, ':'); idx >= 0 {
		leaf = name[idx+1:]
	}
	if !strings.HasPrefix(leaf, "{") {
		return "", false
	}
	if !strings.HasSuffix(leaf, "}") {
		return fmt.Sprintf("invalid lot name: %s", strings.TrimPrefix(leaf, "{")), true
	}
	inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(leaf, "{"), "}"))
	hasDate, hasCost, valid := p.lotNameParts(inner)
	if !valid {
		return fmt.Sprintf("invalid lot name: %s", inner), true
	}
	if !hasDate || !hasCost {
		return fmt.Sprintf("lot subaccount name must contain a date and cost: %s", leaf), true
	}
	return "", false
}

func (p *Parser) lotNameParts(inner string) (hasDate, hasCost, valid bool) {
	name, valid := splitLotName(inner)
	if !valid {
		return false, false, false
	}
	hasDate = name.Date != ""
	if name.Cost == "" {
		return hasDate, false, true
	}
	_, hasCost = p.parseLotCostText(name.Cost)
	return hasDate, hasCost, hasCost
}

// LotName is a parsed hledger 2 lot name: optional date, label and cost, in
// that order.
type LotName struct {
	Date  string
	Label string
	Cost  string
}

// ParseLotName parses the text inside a consolidated lot's braces.
func ParseLotName(inner string) (LotName, bool) {
	return splitLotName(inner)
}

// ParseLotSubaccount parses a final {...} lot component of an account name.
func ParseLotSubaccount(account string) (LotName, bool) {
	leaf := account
	if index := strings.LastIndexByte(account, ':'); index >= 0 {
		leaf = account[index+1:]
	}
	if !strings.HasPrefix(leaf, "{") || !strings.HasSuffix(leaf, "}") {
		return LotName{}, false
	}
	return splitLotName(strings.TrimSpace(leaf[1 : len(leaf)-1]))
}

// splitLotName peels hledger 2 lot-name parts in DLC order, so commas inside a
// quoted label or a cost stay in that part.
func splitLotName(inner string) (LotName, bool) {
	var name LotName
	rest := strings.TrimSpace(inner)
	if len(rest) >= len("2006-01-02") && isLotDate(rest[:len("2006-01-02")]) {
		after := rest[len("2006-01-02"):]
		if after != "" && after[0] != ',' && after[0] != ' ' && after[0] != '\t' {
			return name, false
		}
		name.Date = rest[:len("2006-01-02")]
		rest = strings.TrimSpace(after)
		if rest == "" {
			return name, true
		}
		if !strings.HasPrefix(rest, ",") {
			return name, false
		}
		rest = strings.TrimSpace(rest[1:])
	}
	if strings.HasPrefix(rest, `"`) {
		closing := strings.IndexByte(rest[1:], '"')
		if closing < 0 {
			return name, false
		}
		after := rest[closing+2:]
		trimmed := strings.TrimSpace(after)
		if trimmed == "" {
			name.Label = rest[1 : closing+1]
			return name, true
		}
		if !strings.HasPrefix(trimmed, ",") {
			return name, false
		}
		name.Label = rest[1 : closing+1]
		rest = strings.TrimSpace(trimmed[1:])
	}
	name.Cost = rest
	return name, true
}

func looksConsolidatedLot(inner string) bool {
	if inner == "" {
		return true
	}
	if len(inner) >= len("2006-01-02") && isLotDate(inner[:len("2006-01-02")]) {
		return true
	}
	return strings.HasPrefix(inner, `"`)
}

func findLotBraceClose(input string, start int, total bool) (contentEnd, after int, ok bool) {
	quoted, escaped := false, false
	for i := start; i < len(input); i++ {
		if escaped {
			escaped = false
			continue
		}
		if quoted && input[i] == '\\' {
			escaped = true
			continue
		}
		if input[i] == '"' {
			quoted = !quoted
			continue
		}
		if quoted {
			continue
		}
		if total {
			if i+1 < len(input) && input[i] == '}' && input[i+1] == '}' {
				return i, i + 2, true
			}
			continue
		}
		if input[i] == '}' {
			return i, i + 1, true
		}
	}
	return 0, 0, false
}

func (p *Parser) parseLotCostText(text string) (*ast.Amount, bool) {
	cost := &Parser{
		lexer:                         NewLexerForTarget("  a  "+text, p.target),
		target:                        p.target,
		decimalMark:                   p.decimalMark,
		decimalMarkExplicit:           p.decimalMarkExplicit,
		defaultCommodityDecimalMark:   p.defaultCommodityDecimalMark,
		defaultCommodityDecimalPlaces: p.defaultCommodityDecimalPlaces,
		defaultCommoditySymbol:        p.defaultCommoditySymbol,
		defaultCommodityPosition:      p.defaultCommodityPosition,
		commodityDecimalMarks:         p.commodityDecimalMarks,
		commodityAliases:              p.commodityAliases,
		initialCommodityDecimalMarks:  p.initialCommodityDecimalMarks,
	}
	cost.advance() // indentation
	cost.advance() // account
	cost.advance() // first amount token
	amount := cost.parseAmount()
	if amount == nil || len(cost.errors) > 0 {
		return nil, false
	}
	if cost.current.Type != TokenEOF {
		return nil, false
	}
	return amount, true
}

func isLotDate(text string) bool {
	_, err := time.Parse("2006-01-02", text)
	return err == nil
}

// resolveAccountName applies the parent account and the aliases in force to
// the account written at the current token. An alias that cannot be applied is
// reported there, as hledger reports it.
func (p *Parser) resolveAccountName(name string) string {
	resolvedName := name
	if p.target.IsV2() {
		aliased, err := applyAliases(p.aliases, resolvedName)
		if err != nil {
			p.errorAt(p.current.Pos, p.current.End, "problem in account alias applied to %s: %v", name, err)
		}
		resolvedName = aliased
		if prefix := p.getAccountPrefix(); prefix != "" {
			resolvedName = prefix + ":" + resolvedName
		}
		return resolvedName
	}
	if prefix := p.getAccountPrefix(); prefix != "" {
		resolvedName = prefix + ":" + resolvedName
	}
	aliased, err := applyAliases(p.aliases, resolvedName)
	if err != nil {
		p.errorAt(p.current.Pos, p.current.End, "problem in account alias applied to %s: %v", name, err)
	}
	return aliased
}

// ApplyAliases rewrites an account name with the aliases in force in context.
// hledger applies them, but not `apply account`, to the transactions of an
// included CSV file (checked on 1.99.5). A regex alias that cannot be applied
// leaves the name as it is.
func ApplyAliases(context Context, name string) string {
	aliased, err := applyAliases(context.aliases, name)
	if err != nil {
		return name
	}
	return aliased
}

// ApplyContextExports returns a clone of initial with declared commodity styles
// from exports merged in. Other parse-affecting state remains local.
func ApplyContextExports(initial Context, exports ContextExports) Context {
	context := cloneContext(initial)
	for symbol, mark := range exports.commodityDecimalMarks {
		context.commodityDecimalMarks[symbol] = mark
	}
	for alias, symbol := range exports.commodityAliases {
		context.commodityAliases[alias] = symbol
	}
	return context
}

// MergeContextExports combines exports in source order. Later styles override
// earlier styles for the same commodity.
func MergeContextExports(exports ...ContextExports) ContextExports {
	merged := ContextExports{
		commodityDecimalMarks: make(map[string]string),
		commodityAliases:      make(map[string]string),
	}
	for _, export := range exports {
		for symbol, mark := range export.commodityDecimalMarks {
			merged.commodityDecimalMarks[symbol] = mark
		}
		for alias, symbol := range export.commodityAliases {
			merged.commodityAliases[alias] = symbol
		}
	}
	return merged
}

func (p *Parser) context() Context {
	return cloneContext(p.liveContext())
}

// liveContext returns the parser's state without copying it, so the result
// aliases maps and slices the parser goes on to mutate. It must not outlive the
// call that asked for it; context returns a snapshot that can.
func (p *Parser) liveContext() Context {
	return Context{
		target:                        p.target,
		defaultYear:                   p.defaultYear,
		defaultYearDigits:             p.defaultYearDigits,
		decimalMark:                   p.decimalMark,
		decimalMarkExplicit:           p.decimalMarkExplicit,
		defaultCommodityDecimalMark:   p.defaultCommodityDecimalMark,
		defaultCommodityDecimalPlaces: p.defaultCommodityDecimalPlaces,
		defaultCommoditySymbol:        p.defaultCommoditySymbol,
		defaultCommodityPosition:      p.defaultCommodityPosition,
		commodityDecimalMarks:         p.commodityDecimalMarks,
		commodityAliases:              p.commodityAliases,
		accountPrefixes:               p.accountPrefixes,
		aliases:                       p.aliases,
	}
}

// checkpoint records the context after a directive. Most directives leave it
// alone (a price history is thousands of them), so an unchanged context shares
// the previous snapshot rather than copying every commodity once per directive.
func (p *Parser) checkpoint() {
	var context Context
	if last := len(p.checkpoints) - 1; last >= 0 && p.checkpoints[last].Context.Equal(p.liveContext()) {
		context = p.checkpoints[last].Context
	} else {
		context = p.context()
	}
	p.checkpoints = append(p.checkpoints, ContextCheckpoint{
		Offset:  p.current.Pos.Offset,
		Context: context,
	})
}

func (p *Parser) contextExports() ContextExports {
	exports := ContextExports{
		commodityDecimalMarks: make(map[string]string),
		commodityAliases:      make(map[string]string),
	}
	for symbol, mark := range p.commodityDecimalMarks {
		if initialMark, ok := p.initialCommodityDecimalMarks[symbol]; !ok || initialMark != mark {
			exports.commodityDecimalMarks[symbol] = mark
		}
	}
	for alias, symbol := range p.commodityAliases {
		exports.commodityAliases[alias] = symbol
	}
	return exports
}

func (p *Parser) mergeExports(exports ContextExports) {
	for symbol, mark := range exports.commodityDecimalMarks {
		p.commodityDecimalMarks[symbol] = mark
	}
	for alias, symbol := range exports.commodityAliases {
		p.commodityAliases[alias] = symbol
	}
}

func cloneContext(context Context) Context {
	return Context{
		target:                        context.target,
		defaultYear:                   context.defaultYear,
		defaultYearDigits:             context.defaultYearDigits,
		decimalMark:                   context.decimalMark,
		decimalMarkExplicit:           context.decimalMarkExplicit,
		defaultCommodityDecimalMark:   context.defaultCommodityDecimalMark,
		defaultCommodityDecimalPlaces: context.defaultCommodityDecimalPlaces,
		defaultCommoditySymbol:        context.defaultCommoditySymbol,
		defaultCommodityPosition:      context.defaultCommodityPosition,
		commodityDecimalMarks:         cloneStringMap(context.commodityDecimalMarks),
		commodityAliases:              cloneStringMap(context.commodityAliases),
		accountPrefixes:               append([]string(nil), context.accountPrefixes...),
		aliases:                       append([]accountAlias(nil), context.aliases...),
	}
}

func cloneStringMap(source map[string]string) map[string]string {
	result := make(map[string]string, len(source))
	for key, value := range source {
		result[key] = value
	}
	return result
}

func (p *Parser) skipToNextLine() {
	for p.current.Type != TokenNewline && p.current.Type != TokenEOF {
		p.advance()
	}
	if p.current.Type == TokenNewline {
		p.advance()
	}
}

// skipIndentedBlock consumes the posting-looking lines that follow a failed
// transaction header, so one broken header line produces a single diagnostic
// instead of one "unexpected content" error per posting.
func (p *Parser) skipIndentedBlock() {
	for {
		switch p.current.Type {
		case TokenNewline:
			p.advance()
		case TokenIndent:
			p.skipToNextLine()
		default:
			return
		}
	}
}

func (p *Parser) error(format string, args ...any) {
	// At a line break the token ends on the next line, so the error points at
	// the last token of the line instead.
	if (p.current.Type == TokenNewline || p.current.Type == TokenEOF) && p.prevPos.Line == p.current.Pos.Line && p.prevPos.Offset < p.current.Pos.Offset {
		p.errorCodeAt(CodeParseError, p.prevPos, p.current.Pos, format, args...)
		return
	}
	p.errorCodeAt(CodeParseError, p.current.Pos, p.current.End, format, args...)
}

func (p *Parser) errorAt(pos, end Position, format string, args ...any) {
	p.errorCodeAt(CodeParseError, pos, end, format, args...)
}

// errorCode records an error under an explicit code, using the current token as
// the range.
func (p *Parser) errorCode(code string, format string, args ...any) {
	p.errorCodeAt(code, p.current.Pos, p.current.End, format, args...)
}

// errorCodeAt records an error under an explicit code and range.
func (p *Parser) errorCodeAt(code string, pos, end Position, format string, args ...any) {
	p.errors = append(p.errors, ParseError{
		Message: fmt.Sprintf(format, args...),
		Code:    code,
		Pos:     pos,
		End:     end,
	})
}

func descRange(pos Position, text string) ast.Range {
	return ast.Range{
		Start: toASTPosition(pos),
		End: ast.Position{
			Line:   pos.Line,
			Column: pos.Column + utf8.RuneCountInString(text),
			Offset: pos.Offset + len(text),
		},
	}
}

func fromASTPosition(pos ast.Position) Position {
	return Position{Line: pos.Line, Column: pos.Column, Offset: pos.Offset}
}

func toASTPosition(pos Position) ast.Position {
	return ast.Position{
		Line:   pos.Line,
		Column: pos.Column,
		Offset: pos.Offset,
	}
}

// resolveDecimalMark returns the decimal mark in force for a commodity, the way
// hledger picks one: a decimal-mark directive wins, then the commodity's own
// style, then the style of the D directive, which is the fallback for every
// commodity and not only the one it names. "" means nothing is declared.
func (p *Parser) resolveDecimalMark(commodity string) string {
	if p.decimalMarkExplicit {
		return p.decimalMark
	}
	if mark := p.commodityDecimalMarks[commodity]; mark != "" {
		return mark
	}
	return p.defaultCommodityDecimalMark
}

// numberInFormat returns the number written in a commodity format string. It
// is read by the rules of a commodity directive line, so the symbol is taken
// from the side it is actually written on: in `, 1.000,` the comma before the
// number is the symbol and the one after it is the decimal mark.
func numberInFormat(format string, version target.Target) string {
	return parseCommodityText(format, Position{}, version).number
}

// isAmbiguousNumber reports whether a written number could be read with either
// decimal mark: it has one separator, and nothing else to tell its role.
func isAmbiguousNumber(number string) bool {
	return !strings.Contains(number, " ") && strings.Count(number, ".")+strings.Count(number, ",") == 1
}

var leadingDecimalNumber = regexp.MustCompile(`^[.,][0-9]+([eE][+-]?[0-9]+)?$`)

// isLeadingDecimalNumber reports whether number is a decimal mark followed by
// digits and an optional exponent, such as ".5", ",5" or ".5E2".
func isLeadingDecimalNumber(number string) bool {
	return leadingDecimalNumber.MatchString(number)
}

func hasExponent(number string) bool {
	return strings.ContainsAny(number, "eE")
}

// hasDigitGroupSeparator reports whether the mantissa of a number, written as
// raw and read as normalized, contains a digit group separator. A separator
// left over once the decimal mark is accounted for is a group separator. A
// separator with no digits after it is read as the decimal mark whatever mark is
// in force.
func hasDigitGroupSeparator(raw, normalized string) bool {
	mantissa, _, _ := strings.Cut(strings.ToUpper(raw), "E")
	normalizedMantissa, _, _ := strings.Cut(strings.ToUpper(normalized), "E")
	if strings.Contains(mantissa, " ") {
		return true
	}
	marks := strings.Count(normalizedMantissa, ".")
	if strings.HasSuffix(mantissa, ".") || strings.HasSuffix(mantissa, ",") {
		marks = 1
	}
	return strings.Count(mantissa, ".")+strings.Count(mantissa, ",") > marks
}

// numberDecimalMark returns the decimal mark of a number written in a commodity
// or D directive, or "" when it has none. hledger reads these numbers like any
// amount, so a lone separator that is not the mark already in force is a digit
// group separator and the number has no decimal mark.
func numberDecimalMark(number, inForce string) string {
	last := strings.LastIndexAny(number, ".,")
	if last < 0 {
		return ""
	}
	if strings.HasPrefix(number, ".") {
		// A number without an integer part always uses "." as its mark.
		return "."
	}
	mark := number[last : last+1]
	if last == len(number)-1 {
		// A separator with no digits after it is the decimal mark, whichever mark
		// is in force.
		return mark
	}
	if isAmbiguousNumber(number) {
		if inForce != "" && inForce != mark {
			return ""
		}
		return mark
	}
	if strings.ContainsAny(number[:last], ".,") && !strings.ContainsAny(number[:last], otherDecimalMark(mark)) {
		// Only one separator kind, used repeatedly: digit groups.
		return ""
	}
	return mark
}

// invalidSeparatorAt returns the byte offset of a separator that hledger rejects
// as an invalid use of separator, or -1 when the number has none.
//
// hledger reads the longest number it can: digits, then digit groups that all
// use one separator (".", "," or a space), then an optional decimal mark that
// differs from that separator, with or without digits after it. A "." or ","
// right after such a number cannot start anything else, so hledger rejects it:
// 1..0, 1.,0, 1.000., 1,000.00., 1 000.00, all fail at their last separator. The
// exponent is read after this check, so only the mantissa is examined.
func invalidSeparatorAt(number string) int {
	mantissa := number
	if i := strings.IndexAny(number, "eE"); i >= 0 {
		mantissa = number[:i]
	}
	isMark := func(c byte) bool { return c == '.' || c == ',' }
	isDigit := func(i int) bool { return i < len(mantissa) && mantissa[i] >= '0' && mantissa[i] <= '9' }
	i := 0
	digits := func() bool {
		start := i
		for isDigit(i) {
			i++
		}
		return i > start
	}

	switch {
	case i < len(mantissa) && isMark(mantissa[i]):
		// A leading decimal mark needs digits after it; a number without them is
		// reported elsewhere.
		i++
		if !digits() {
			return -1
		}
	case !digits():
		return -1
	case i < len(mantissa) && (isMark(mantissa[i]) || mantissa[i] == ' ') && isDigit(i+1):
		separator := mantissa[i]
		i++
		digits()
		for i < len(mantissa) && mantissa[i] == separator && isDigit(i+1) {
			i++
			digits()
		}
		if i < len(mantissa) && isMark(mantissa[i]) && mantissa[i] != separator {
			i++
			digits()
		}
	case i < len(mantissa) && isMark(mantissa[i]):
		// A decimal mark with no digits after it, as in 10.
		i++
	}

	if i < len(mantissa) && isMark(mantissa[i]) {
		return i
	}
	return -1
}

// invalidSeparatorMessage is the error for a number with a separator hledger
// cannot read.
const invalidSeparatorMessage = "invalid number: invalid use of separator"

func otherDecimalMark(mark string) string {
	if mark == "." {
		return ","
	}
	return "."
}

func normalizeNumberWithMark(s, decimalMark string) string {
	var dm byte
	if decimalMark == "," {
		dm = ','
	} else {
		dm = '.'
	}

	var groupSep byte
	if dm == ',' {
		groupSep = '.'
	} else {
		groupSep = ','
	}

	var b strings.Builder
	b.Grow(len(s))

	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch ch {
		case groupSep:
			// skip group separator
		case dm:
			b.WriteByte('.')
		default:
			b.WriteByte(ch)
		}
	}

	return b.String()
}

func normalizeNumber(s, decimalMark string) string {
	if decimalMark != "" {
		return normalizeNumberWithMark(s, decimalMark)
	}

	var dotCount, commaCount int
	var lastDot, lastComma int

	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '.':
			dotCount++
			lastDot = i
		case ',':
			commaCount++
			lastComma = i
		}
	}

	if dotCount == 0 && commaCount == 0 {
		return s
	}

	if dotCount == 0 && commaCount == 1 {
		return s[:lastComma] + "." + s[lastComma+1:]
	}

	if dotCount == 1 && commaCount == 0 {
		return s
	}

	if commaCount > 1 && dotCount == 0 {
		return removeSeparator(s, ',')
	}

	if dotCount > 1 && commaCount == 0 {
		return removeSeparator(s, '.')
	}

	var decimalPos int

	if dotCount > 0 && commaCount == 1 && lastComma > lastDot {
		decimalPos = lastComma
	} else if commaCount > 0 && dotCount == 1 && lastDot > lastComma {
		decimalPos = lastDot
	} else if dotCount > 0 && commaCount == 1 {
		decimalPos = lastDot
	}

	var b strings.Builder
	b.Grow(len(s))

	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch ch {
		case '.', ',':
			if i == decimalPos {
				b.WriteByte('.')
			}
		default:
			b.WriteByte(ch)
		}
	}

	return b.String()
}

// integerLen returns the length in bytes of raw, a written number, before its
// decimal mark, or of its mantissa when it has none. normalized is raw as read,
// with "." for its decimal mark, so the mark found by the reading is used rather
// than guessed again: in `1 250.50` the space groups digits, and in `12.` the
// mark ends the number.
func integerLen(raw, normalized string) int {
	mantissa, _, _ := strings.Cut(strings.ToUpper(normalized), "E")
	integer, _, _ := strings.Cut(mantissa, ".")
	digits := 0
	for i := 0; i < len(integer); i++ {
		if integer[i] >= '0' && integer[i] <= '9' {
			digits++
		}
	}
	if i := strings.IndexAny(raw, "eE"); i >= 0 {
		raw = raw[:i]
	}
	if digits == 0 {
		return 0
	}
	seen := 0
	for i := 0; i < len(raw); i++ {
		if raw[i] >= '0' && raw[i] <= '9' {
			seen++
			if seen == digits {
				return i + 1
			}
		}
	}
	return len(raw)
}

func removeSeparator(s string, sep byte) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != sep {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func isCommodityToken(t TokenType) bool {
	return t == TokenCommodity || t == TokenQuotedCommodity
}

func isValidCommodityText(value string) bool {
	if len(value) == 0 {
		return false
	}
	hasLetter := false
	for _, r := range value {
		if unicode.IsLetter(r) {
			hasLetter = true
		} else if !unicode.IsDigit(r) {
			return false
		}
	}
	return hasLetter
}
