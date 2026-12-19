package filter

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

type scanner struct {
	input  string
	offset int
	line   int
	column int
}

func newScanner(input string) scanner {
	return scanner{input: input, line: 1, column: 1}
}

func (s *scanner) next() (lexeme, error) {
	s.skipWhitespace()
	start := s.position()
	if s.done() {
		return lexeme{kind: tokenEOF, start: start, end: start}, nil
	}

	current := s.peek()
	if kind, ok := punctuationTokens[current]; ok {
		return s.single(kind, start), nil
	}
	switch {
	case current == '=':
		return s.scanPair('=', tokenEqual, start)
	case current == '!':
		return s.scanPair('=', tokenNotEqual, start)
	case current == '<':
		return s.scanOptionalPair('=', tokenLess, tokenLessEqual, start), nil
	case current == '>':
		return s.scanOptionalPair('=', tokenGreater, tokenGreaterEqual, start), nil
	case current == '\'':
		return s.scanString(start)
	case current == '-' || isASCIIDigit(current):
		return s.scanNumber(start)
	case identifierRune(current, true):
		return s.scanIdentifier(start), nil
	default:
		return lexeme{}, newSyntaxError(start, string(current), "invalid character")
	}
}

var punctuationTokens = map[rune]tokenKind{
	'(': tokenLeftParen,
	')': tokenRightParen,
	'[': tokenLeftBracket,
	']': tokenRightBracket,
	',': tokenComma,
}

func (s *scanner) scanPair(second rune, kind tokenKind, start Position) (lexeme, error) {
	first := s.take()
	if s.done() || s.peek() != second {
		return lexeme{}, newSyntaxError(start, string(first), fmt.Sprintf("expected %q", second))
	}
	s.take()
	return lexeme{kind: kind, literal: kind.string(), start: start, end: s.position()}, nil
}

func (s *scanner) scanOptionalPair(second rune, single, paired tokenKind, start Position) lexeme {
	s.take()
	kind := single
	if !s.done() && s.peek() == second {
		s.take()
		kind = paired
	}
	return lexeme{kind: kind, literal: kind.string(), start: start, end: s.position()}
}

func (s *scanner) scanString(start Position) (lexeme, error) {
	s.take()
	var value strings.Builder
	for !s.done() {
		current := s.take()
		if current == '\'' {
			return lexeme{
				kind: tokenString, literal: value.String(),
				start: start, end: s.position(),
			}, nil
		}
		if current != '\\' {
			value.WriteRune(current)
			continue
		}
		escapePosition := Position{Line: s.line, Column: s.column - 1}
		if s.done() {
			return lexeme{}, newSyntaxError(escapePosition, "\\", "unterminated string escape")
		}
		escaped := s.take()
		unescaped, ok := unescape(escaped)
		if !ok {
			return lexeme{}, newSyntaxError(
				escapePosition,
				"\\"+string(escaped),
				"invalid string escape",
			)
		}
		value.WriteRune(unescaped)
	}
	return lexeme{}, newSyntaxError(start, "", "unterminated string literal")
}

func unescape(r rune) (rune, bool) {
	switch r {
	case 'n':
		return '\n', true
	case 't':
		return '\t', true
	case 'r':
		return '\r', true
	case '\'', '"', '\\':
		return r, true
	default:
		return 0, false
	}
}

func (s *scanner) scanNumber(start Position) (lexeme, error) {
	begin := s.offset
	s.accept('-')
	if !s.takeDigits() {
		return lexeme{}, newSyntaxError(start, "-", "expected digit after '-'")
	}
	if s.accept('.') && !s.takeDigits() {
		return lexeme{}, newSyntaxError(start, s.input[begin:s.offset], "expected digit after decimal point")
	}
	if s.accept('e', 'E') {
		s.accept('+', '-')
		if !s.takeDigits() {
			return lexeme{}, newSyntaxError(start, s.input[begin:s.offset], "expected digit in exponent")
		}
	}

	number, err := canonicalNumber(s.input[begin:s.offset])
	if err != nil {
		return lexeme{}, newSyntaxError(start, s.input[begin:s.offset], err.Error())
	}
	return lexeme{kind: tokenNumber, literal: number, start: start, end: s.position()}, nil
}

func (s *scanner) accept(candidates ...rune) bool {
	if s.done() || !slices.Contains(candidates, s.peek()) {
		return false
	}
	s.take()
	return true
}

func (s *scanner) takeDigits() bool {
	taken := false
	for !s.done() && isASCIIDigit(s.peek()) {
		s.take()
		taken = true
	}
	return taken
}

func (s *scanner) scanIdentifier(start Position) lexeme {
	begin := s.offset
	for !s.done() && identifierRune(s.peek(), false) {
		s.take()
	}
	literal := s.input[begin:s.offset]
	kind := keywordKind(literal)
	switch kind {
	case tokenIdent:
		// A surviving selector must not retain the entire input after normalization.
		literal = strings.Clone(literal)
	case tokenTrue, tokenFalse:
		literal = strings.ToLower(literal)
	default:
		literal = kind.string()
	}
	return lexeme{kind: kind, literal: literal, start: start, end: s.position()}
}

func keywordKind(literal string) tokenKind {
	switch strings.ToLower(literal) {
	case "true":
		return tokenTrue
	case "false":
		return tokenFalse
	case string(OpAnd):
		return tokenAnd
	case string(OpOr):
		return tokenOr
	case string(OpNot):
		return tokenNot
	case string(OpIn):
		return tokenIn
	case string(OpHas):
		return tokenHas
	case string(OpLike):
		return tokenLike
	case string(OpIs):
		return tokenIs
	case string(LiteralNull):
		return tokenNull
	default:
		return tokenIdent
	}
}

func (s *scanner) single(kind tokenKind, start Position) lexeme {
	s.take()
	return lexeme{kind: kind, literal: kind.string(), start: start, end: s.position()}
}

func (s *scanner) skipWhitespace() {
	for !s.done() && unicode.IsSpace(s.peek()) {
		s.take()
	}
}

func (s *scanner) done() bool { return s.offset >= len(s.input) }

func (s *scanner) peek() rune { r, _ := utf8.DecodeRuneInString(s.input[s.offset:]); return r }

func (s *scanner) take() rune {
	current, size := utf8.DecodeRuneInString(s.input[s.offset:])
	s.offset += size
	if current == '\n' {
		s.line++
		s.column = 1
	} else {
		s.column++
	}
	return current
}

func (s *scanner) position() Position {
	return Position{Line: s.line, Column: s.column}
}

func isASCIIDigit(r rune) bool { return r >= '0' && r <= '9' }
