package ast

import "github.com/shopspring/decimal"

type Range struct {
	Start Position
	End   Position
}

type Position struct {
	Line   int
	Column int
	Offset int
}

type Journal struct {
	Transactions         []Transaction
	PeriodicTransactions []PeriodicTransaction
	AutoPostingRules     []AutoPostingRule
	Directives           []Directive
	Comments             []Comment
	Includes             []Include
}

type Transaction struct {
	Date             Date
	Date2            *Date
	Status           Status
	Code             string
	Description      string
	DescriptionRange Range
	Payee            string
	Note             string
	Postings         []Posting
	Tags             []Tag
	Comments         []Comment
	Range            Range
}

type PeriodicTransaction struct {
	// Year is the year its postings read a date without one in: the Y directive
	// in force where the transaction is written, else the current year.
	Year             int
	Period           string
	Status           Status
	Code             string
	Description      string
	DescriptionRange Range
	Payee            string
	Note             string
	Postings         []Posting
	Tags             []Tag
	Comments         []Comment
	Range            Range
}

type AutoPostingRule struct {
	Query    string
	Postings []Posting
	Comments []Comment
	Range    Range
}

type Date struct {
	Year  int
	Month int
	Day   int
	// YearDigits holds a year too large for Year, written without leading
	// zeros. Year is then math.MaxInt, so the date still sorts after every
	// year Year can hold. It is empty for every other date.
	YearDigits string
	Range      Range
}

type Status int

const (
	StatusNone Status = iota
	StatusPending
	StatusCleared
)

type Posting struct {
	Status           Status
	Account          Account
	Amount           *Amount
	BalanceAssertion *BalanceAssertion
	Cost             *Cost
	LotPrice         *LotPrice
	Comment          string
	// CommentRange is the range of the inline comment token, used to preserve a
	// hand-aligned comment column.
	CommentRange Range
	Tags         []Tag
	Virtual      VirtualType
	// Multiplier marks an auto posting rule amount written as `*AMOUNT`: the
	// generated posting gets the matched amount multiplied by Amount. hledger
	// accepts it only in auto posting rules, and also without an amount.
	Multiplier bool
	Range      Range
	// LotSubaccountCost is read with the number format in force at this posting.
	LotSubaccountCost *Amount
	// UnparsedTail marks text on the posting line that the parser did not
	// consume (for example `:=` balance assignment, which hledger 1.52 rejects).
	// The formatter leaves such lines untouched instead of rebuilding them from
	// the AST and losing the text.
	UnparsedTail Range
}

type VirtualType int

const (
	VirtualNone VirtualType = iota
	VirtualBalanced
	VirtualUnbalanced
)

type Account struct {
	Name         string // Original name from file (for formatting)
	ResolvedName string // Full name with apply account prefix (for validation)
	Range        Range
}

// GetResolvedName returns ResolvedName if set, otherwise Name
func (a Account) GetResolvedName() string {
	if a.ResolvedName != "" {
		return a.ResolvedName
	}
	return a.Name
}

type Amount struct {
	Quantity            decimal.Decimal
	RawQuantity         string
	Commodity           Commodity
	SignBeforeCommodity bool
	Range               Range
	// QuantityRange is where the number is written: its digits and separators,
	// without a sign or commodity. It is the zero Range for an amount not read
	// from a written number, such as an arithmetic expression.
	QuantityRange Range
	// IntegerLen is the length in bytes of the written number before its decimal
	// mark, or of its whole mantissa when it has none: `12` of `1 250.50` is 5.
	// It is where the parser found the mark, so the text need not be read again.
	IntegerLen int
	// DecimalMark is the mark in force where the amount is written, "." or ",",
	// or "" when nothing is declared. A number rewritten at this position has to
	// use it, whatever style the commodity declares elsewhere.
	DecimalMark string
	// SymbolDecimalMark is, for an amount that inherited its symbol from the
	// D directive, the mark in force at this position for amounts written with
	// that symbol. It can differ from DecimalMark, so text that names the symbol
	// has to use it to read back as the same value.
	SymbolDecimalMark string
	// RawExpression keeps the source of an hledger 2 arithmetic amount, so the
	// formatter writes the expression instead of its computed value.
	RawExpression string
	// Calculated marks a result of * or /, and Unrounded keeps its exact result
	// for the transaction-level rounding pass.
	Calculated bool
	Unrounded  decimal.Decimal
	// ExpressionPrecisions records each operand's written precision, which
	// hledger uses when rounding a calculated result.
	ExpressionPrecisions map[string]int32
}

type Commodity struct {
	Symbol string
	// Alias is the commodity spelling written in the journal when Symbol is a
	// canonical commodity declared through an alias: tag.
	Alias  string
	Quoted bool
	// Inferred marks an amount that was written without a commodity symbol and
	// inherited the journal's default commodity (the `D` directive) instead.
	// The amount belongs to Symbol for every semantic purpose, but it has no
	// commodity text of its own: Range is the zero Range and features that
	// point at written text must use WrittenSymbol.
	Inferred bool
	Position CommodityPosition
	Range    Range
}

// WrittenSymbol returns the commodity symbol as it appears in the source, or
// "" when the amount was written without one. Use it wherever a range or a
// rendered amount is meant to mirror the document; use Symbol for semantics.
func (c Commodity) WrittenSymbol() string {
	if c.Inferred {
		return ""
	}
	if c.Alias != "" {
		return c.Alias
	}
	return c.Symbol
}

type CommodityPosition int

const (
	CommodityLeft CommodityPosition = iota
	CommodityRight
)

type Cost struct {
	Amount  Amount
	IsTotal bool
	Range   Range
	// Places, when set, is the number of decimals the cost literal is written
	// with, in place of those of Amount.Quantity. The analyzer sets it on a cost
	// it rebuilds from a running balance: hledger keeps the literal of the first
	// amount added under a cost, while the quantity can be a sum with more
	// decimals. A parsed cost leaves it nil.
	Places *int32
}

type LotPrice struct {
	Cost    *Amount
	IsTotal bool
	// Fixed marks the `{=PRICE}` / `{{=PRICE}}` form, which states the lot cost
	// outright instead of the per-unit price.
	Fixed bool
	// Braces marks a written `{...}` or `{{...}}`, which hledger reads even
	// when it is empty: `{}` is a lot annotation without a cost, not no lot.
	Braces bool
	// Consolidated marks hledger 2 syntax inside the braces: an optional date,
	// optional quoted label and optional cost, instead of Ledger's separate
	// [date] and (label) annotations.
	Consolidated bool
	Date         string
	Label        string
	// Noted marks a written `(...)` note; an empty `()` is still a note.
	Noted bool
	Range Range
}

type BalanceAssertion struct {
	Amount      Amount
	Cost        *Cost
	IsStrict    bool
	IsInclusive bool
	Range       Range
}

type Directive interface {
	directive()
	GetRange() Range
}

type AccountDirective struct {
	Account Account
	Tags    []Tag
	Comment string
	Subdirs map[string]string
	Range   Range
}

func (AccountDirective) directive()        {}
func (d AccountDirective) GetRange() Range { return d.Range }

type CommodityDirective struct {
	Commodity Commodity
	Format    string
	Alias     []string
	Tags      []Tag
	Note      string
	Subdirs   map[string]string
	Range     Range
}

func (CommodityDirective) directive()        {}
func (d CommodityDirective) GetRange() Range { return d.Range }

type Include struct {
	Path  string
	Range Range
}

func (Include) directive()        {}
func (i Include) GetRange() Range { return i.Range }

type PriceDirective struct {
	Date      Date
	Commodity Commodity
	Price     Amount
	Range     Range
}

func (PriceDirective) directive()        {}
func (d PriceDirective) GetRange() Range { return d.Range }

type YearDirective struct {
	Year  int
	Range Range
}

func (YearDirective) directive()        {}
func (d YearDirective) GetRange() Range { return d.Range }

type DefaultCommodityDirective struct {
	Symbol string
	Format string
	Range  Range
}

func (DefaultCommodityDirective) directive()        {}
func (d DefaultCommodityDirective) GetRange() Range { return d.Range }

type DecimalMarkDirective struct {
	Mark  string
	Range Range
}

func (DecimalMarkDirective) directive()        {}
func (d DecimalMarkDirective) GetRange() Range { return d.Range }

type PayeeDirective struct {
	Name  string
	Range Range
}

func (PayeeDirective) directive()        {}
func (d PayeeDirective) GetRange() Range { return d.Range }

type TagDirective struct {
	Name  string
	Range Range
}

func (TagDirective) directive()        {}
func (d TagDirective) GetRange() Range { return d.Range }

type AssertSkip struct {
	Period  string
	Comment string
	Range   Range
}

type AssertDirective struct {
	Kind    string
	Period  string
	Query   string
	Comment string
	Skips   []AssertSkip
	Range   Range
}

func (AssertDirective) directive()        {}
func (d AssertDirective) GetRange() Range { return d.Range }

type AliasDirective struct {
	Original string
	Alias    string
	IsRegex  bool
	Range    Range
}

func (AliasDirective) directive()        {}
func (d AliasDirective) GetRange() Range { return d.Range }

type Comment struct {
	Text string
	Tags []Tag
	// Marker is the character that opened the comment: ';', or '#' on an indented
	// line. hledger reads only ';' lines as comments of the posting above them.
	Marker byte
	Range  Range
}

type Tag struct {
	Name  string
	Value string
	Range Range
}
