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

// ValidateAmount parses text as one posting amount with its optional lot
// annotations and cost, and requires it to consume the whole line.
func ValidateAmount(text string, options AmountValidation) error {
	lexer := NewLexerForTarget("  "+text+"\n", options.Target)
	p := &Parser{
		lexer:               lexer,
		target:              options.Target,
		decimalMark:         options.DecimalMark,
		decimalMarkExplicit: options.DecimalMark != "",
	}
	p.advance() // indentation
	p.advance() // first token of the amount
	amount, err := p.parseAmountOrExpression()
	if err != nil {
		return err
	}
	if amount == nil {
		return fmt.Errorf("expected an amount")
	}
	posting := &ast.Posting{Amount: amount}
	p.parseLotAnnotations(posting)
	if len(p.errors) > 0 {
		return fmt.Errorf("%s", p.errors[0].Message)
	}
	if p.current.Type != TokenNewline && p.current.Type != TokenEOF {
		return fmt.Errorf("unexpected content after the amount: %s", p.current.Value)
	}
	return nil
}
