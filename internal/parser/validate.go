package parser

import (
	"fmt"

	"github.com/juev/hledger-lsp/internal/ast"
	"github.com/juev/hledger-lsp/internal/target"
)

// AmountValidation describes the rules-file context of a value that is checked
// as a posting amount. The value must be literal: dynamic CSV templates have an
// unknown type until a record is read, so callers leave those to hledger.
type AmountValidation struct {
	Target      target.Target
	DecimalMark string
}

// ParseAmount parses text as one posting amount with its optional lot
// annotations and cost, and requires it to consume the whole line.
func ParseAmount(text string, options AmountValidation) (*ast.Amount, error) {
	lexer := NewLexerForTarget("  a  "+text+"\n", options.Target)
	p := &Parser{
		lexer:               lexer,
		target:              options.Target,
		decimalMark:         options.DecimalMark,
		decimalMarkExplicit: options.DecimalMark != "",
	}
	p.advance() // indentation
	p.advance() // synthetic account
	p.advance() // first token of the amount
	amount, err := p.parseAmountOrExpression()
	if err != nil {
		return nil, err
	}
	if amount == nil {
		return nil, fmt.Errorf("expected an amount")
	}
	posting := &ast.Posting{Amount: amount}
	p.parseLotAnnotations(posting)
	if len(p.errors) > 0 {
		return nil, fmt.Errorf("%s", p.errors[0].Message)
	}
	if p.current.Type != TokenNewline && p.current.Type != TokenEOF {
		return nil, fmt.Errorf("unexpected content after the amount: %s", p.current.Value)
	}
	return amount, nil
}

// ValidateAmount parses text and reports whether it is one valid posting amount.
func ValidateAmount(text string, options AmountValidation) error {
	_, err := ParseAmount(text, options)
	return err
}
