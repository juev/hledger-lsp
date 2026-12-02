package parser

import (
	"fmt"
	"strings"

	"github.com/juev/hledger-lsp/internal/ast"
)

type amountExprParser struct {
	parser    *Parser
	text      string
	base      int
	pos       int
	operators bool
}

func (p *Parser) parseAmountExpression(start int) (*ast.Amount, int, bool, error) {
	rest := p.lexer.input[start:]
	if end := strings.IndexByte(rest, '\n'); end >= 0 {
		rest = rest[:end]
	}
	expr := &amountExprParser{parser: p, text: rest, base: start}
	expr.skipSpaces()
	amount, calculated, err := expr.parseAdd()
	if err != nil {
		return nil, 0, false, err
	}
	expr.skipSpaces()
	raw := strings.TrimSpace(rest[:expr.pos])
	end := start + len(strings.TrimRight(rest[:expr.pos], " \t"))
	amount.RawExpression = raw
	amount.Calculated = calculated
	if calculated {
		amount.Unrounded = amount.Quantity
	}
	amount.Range = ast.Range{
		Start: toASTPosition(p.lexer.positionAt(start)),
		End:   toASTPosition(p.lexer.positionAt(end)),
	}
	return amount, end, expr.operators, nil
}

func (e *amountExprParser) parseAdd() (*ast.Amount, bool, error) {
	left, calculated, err := e.parseTerm()
	if err != nil {
		return nil, false, err
	}
	for {
		e.skipSpaces()
		if e.pos >= len(e.text) || (e.text[e.pos] != '+' && e.text[e.pos] != '-') {
			return left, calculated, nil
		}
		op := e.text[e.pos]
		e.operators = true
		e.pos++
		right, rightCalculated, err := e.parseTerm()
		if err != nil {
			return nil, false, err
		}
		if op == '-' {
			right.Quantity = right.Quantity.Neg()
		}
		if err := addAmounts(left, right); err != nil {
			return nil, false, err
		}
		mergeExpressionPrecisions(left, right)
		calculated = calculated || rightCalculated
	}
}

func (e *amountExprParser) parseTerm() (*ast.Amount, bool, error) {
	left, calculated, err := e.parseFactor()
	if err != nil {
		return nil, false, err
	}
	for {
		e.skipSpaces()
		if e.pos >= len(e.text) || (e.text[e.pos] != '*' && e.text[e.pos] != '/') {
			return left, calculated, nil
		}
		op := e.text[e.pos]
		e.operators = true
		e.pos++
		right, _, err := e.parseFactor()
		if err != nil {
			return nil, false, err
		}
		if err := multiplyAmounts(left, right, op); err != nil {
			return nil, false, err
		}
		mergeExpressionPrecisions(left, right)
		calculated = true
	}
}

func (e *amountExprParser) parseFactor() (*ast.Amount, bool, error) {
	e.skipSpaces()
	if e.pos < len(e.text) && e.text[e.pos] == '(' {
		e.pos++
		amount, calculated, err := e.parseAdd()
		if err != nil {
			return nil, false, err
		}
		e.skipSpaces()
		if e.pos >= len(e.text) || e.text[e.pos] != ')' {
			return nil, false, fmt.Errorf("expected ) after amount expression")
		}
		e.pos++
		return amount, calculated, nil
	}
	if e.pos < len(e.text) && (e.text[e.pos] == '+' || e.text[e.pos] == '-') {
		sign := e.text[e.pos]
		save := e.pos
		e.pos++
		e.skipSpaces()
		if e.pos < len(e.text) && e.text[e.pos] == '(' {
			amount, calculated, err := e.parseFactor()
			if err != nil {
				return nil, false, err
			}
			if sign == '-' {
				amount.Quantity = amount.Quantity.Neg()
			}
			return amount, calculated, nil
		}
		e.pos = save
	}
	save := e.pos
	for end := len(e.text); end > e.pos; end-- {
		part := strings.TrimSpace(e.text[e.pos:end])
		if part == "" || !expressionBoundary(e.text, end) {
			continue
		}
		if amount, ok := e.parser.parseAmountText(part); ok {
			e.pos = end
			amount.ExpressionPrecisions = map[string]int32{
				amount.Commodity.Symbol: exactDecimalPlaces(amount.Quantity),
			}
			return amount, false, nil
		}
	}
	e.pos = save
	value := strings.TrimSpace(e.text[e.pos:])
	if len(value) > 20 {
		value = value[:20] + "..."
	}
	return nil, false, fmt.Errorf("cannot read amount expression near %q", value)
}

func expressionBoundary(text string, end int) bool {
	if end >= len(text) {
		return true
	}
	switch text[end] {
	case ' ', '\t', '+', '-', '*', '/', ')', '@', '=', ';', '{', '[':
		return true
	}
	return false
}

func (e *amountExprParser) skipSpaces() {
	for e.pos < len(e.text) && (e.text[e.pos] == ' ' || e.text[e.pos] == '\t') {
		e.pos++
	}
}

func (p *Parser) parseAmountText(text string) (*ast.Amount, bool) {
	for _, prefix := range []struct {
		text     string
		advances int
	}{
		{"  a  ", 3},
		{"  ", 2},
	} {
		sub := &Parser{
			lexer:                        NewLexerForTarget(prefix.text+text, p.target),
			target:                       p.target,
			decimalMark:                  p.decimalMark,
			decimalMarkExplicit:          p.decimalMarkExplicit,
			defaultCommodityDecimalMark:  p.defaultCommodityDecimalMark,
			defaultCommoditySymbol:       p.defaultCommoditySymbol,
			defaultCommodityPosition:     p.defaultCommodityPosition,
			commodityDecimalMarks:        p.commodityDecimalMarks,
			commodityAliases:             p.commodityAliases,
			initialCommodityDecimalMarks: p.initialCommodityDecimalMarks,
		}
		for range prefix.advances {
			sub.advance()
		}
		amount := sub.parseAmount()
		if amount == nil || len(sub.errors) > 0 {
			continue
		}
		if sub.current.Type == TokenAccount || sub.current.Type == TokenCommodity || sub.current.Type == TokenText {
			if !isValidCommodityText(sub.current.Value) || strings.ContainsAny(sub.current.Value, "()") {
				continue
			}
			amount.Commodity = sub.canonicalCommodity(ast.Commodity{
				Symbol:   sub.current.Value,
				Position: ast.CommodityRight,
				Range:    ast.Range{Start: toASTPosition(sub.current.Pos), End: toASTPosition(sub.current.End)},
			})
			sub.advance()
		}
		if sub.current.Type == TokenEOF && !strings.ContainsAny(amount.Commodity.Symbol, "()") {
			return amount, true
		}
	}
	return nil, false
}

func mergeExpressionPrecisions(left, right *ast.Amount) {
	if left.ExpressionPrecisions == nil {
		left.ExpressionPrecisions = make(map[string]int32)
	}
	for commodity, precision := range right.ExpressionPrecisions {
		if precision > left.ExpressionPrecisions[commodity] {
			left.ExpressionPrecisions[commodity] = precision
		}
	}
}

func addAmounts(left, right *ast.Amount) error {
	if left.Commodity.Symbol != "" && right.Commodity.Symbol != "" && left.Commodity.Symbol != right.Commodity.Symbol {
		return fmt.Errorf("can't add amounts with different commodities (%s and %s)", left.Commodity.Symbol, right.Commodity.Symbol)
	}
	if left.Commodity.Symbol == "" {
		left.Commodity = right.Commodity
	}
	left.Quantity = left.Quantity.Add(right.Quantity)
	return nil
}

func multiplyAmounts(left, right *ast.Amount, op byte) error {
	if left.Commodity.Symbol != "" && right.Commodity.Symbol != "" {
		if op == '*' {
			return fmt.Errorf("can't multiply two amounts with commodity symbols")
		}
		return fmt.Errorf("can't divide two amounts with commodity symbols")
	}
	if op == '/' && right.Quantity.IsZero() {
		return fmt.Errorf("division by zero")
	}
	if left.Commodity.Symbol == "" {
		left.Commodity = right.Commodity
	}
	if op == '*' {
		left.Quantity = left.Quantity.Mul(right.Quantity)
	} else {
		left.Quantity = left.Quantity.Div(right.Quantity)
	}
	return nil
}
