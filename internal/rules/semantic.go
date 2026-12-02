package rules

import (
	"strings"

	"github.com/juev/hledger-lsp/internal/lsputil"
	"github.com/juev/hledger-lsp/internal/target"
	"github.com/juev/hledger-lsp/internal/textutil"
)

// SemTokenType represents semantic token type indices for rules files.
// These are remapped via rulesTokenTypeToServer() to the server's token type legend.
type SemTokenType uint32

const (
	SemTokenKeyword   SemTokenType = 0 // if, end
	SemTokenRegexp    SemTokenType = 1 // regex patterns in if blocks
	SemTokenParameter SemTokenType = 2 // field names
	SemTokenComment   SemTokenType = 3 // comment lines
	SemTokenString    SemTokenType = 4 // field values / text
	SemTokenDirective SemTokenType = 5 // directives (skip, fields, date-format, ...)
)

// RulesSemanticToken is a single semantic token for a rules file.
type RulesSemanticToken struct {
	Line      uint32
	Col       uint32
	Length    uint32
	TokenType SemTokenType
}

// SemanticTokens returns semantic tokens for a rules file content under the
// hledger 1 target.
func SemanticTokens(content string) []RulesSemanticToken {
	return SemanticTokensForTarget(content, target.V1)
}

// SemanticTokensForTarget returns semantic tokens for the resolved release line.
func SemanticTokensForTarget(content string, t target.Target) []RulesSemanticToken {
	lexer := NewLexerForTarget(content, t)
	lines := strings.Split(content, "\n")
	var tokens []RulesSemanticToken

	for {
		tok := lexer.Next()
		if tok.Type == TokenEOF {
			break
		}

		line := uint32(tok.Pos.Line - 1)
		byteCol := tok.Pos.Column - 1
		lineText := ""
		if int(line) < len(lines) {
			lineText = strings.TrimRight(lines[line], "\r")
		}
		// Line-1 columns count a byte order mark as one character. The byte
		// column is measured on the text after it, and the mark is added back.
		markUnits := 0
		if line == 0 && strings.HasPrefix(lineText, textutil.BOM) {
			lineText = lineText[len(textutil.BOM):]
			byteCol -= lexer.firstLineShift
			markUnits = lexer.firstLineShift
		}
		col := uint32(lsputil.ByteOffsetToUTF16(lineText, byteCol) + markUnits)
		length := uint32(lsputil.UTF16Len(tok.Value))

		switch tok.Type {
		case TokenComment:
			tokens = append(tokens, RulesSemanticToken{
				Line:      line,
				Col:       col,
				Length:    length,
				TokenType: SemTokenComment,
			})

		case TokenDirective:
			tokens = append(tokens, RulesSemanticToken{
				Line:      line,
				Col:       col,
				Length:    length,
				TokenType: SemTokenDirective,
			})

		case TokenIfKeyword, TokenEndKeyword:
			tokens = append(tokens, RulesSemanticToken{
				Line:      line,
				Col:       col,
				Length:    length,
				TokenType: SemTokenKeyword,
			})

		case TokenFieldName:
			tokens = append(tokens, RulesSemanticToken{
				Line:      line,
				Col:       col,
				Length:    length,
				TokenType: SemTokenParameter,
			})

		case TokenRegex:
			tokens = append(tokens, RulesSemanticToken{
				Line:      line,
				Col:       col,
				Length:    length,
				TokenType: SemTokenRegexp,
			})

		case TokenText:
			tokens = append(tokens, RulesSemanticToken{
				Line:      line,
				Col:       col,
				Length:    length,
				TokenType: SemTokenString,
			})

		case TokenNewline, TokenIndent, TokenSeparator:
			// intentionally skipped: structural tokens carry no semantic meaning
		}
	}

	return tokens
}
