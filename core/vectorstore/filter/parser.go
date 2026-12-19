package filter

import (
	"fmt"
)

type parser struct {
	scanner scanner
	current lexeme
	// nesting counts the open parentheses and NOT operators parseNot is
	// recursing through, so hostile input cannot exhaust the stack before
	// an expression can be constructed.
	nesting int
}

func (p *parser) parse() (Predicate, error) {
	expr, err := p.parseOr()
	if err != nil {
		return Predicate{}, err
	}
	if p.current.kind != tokenEOF {
		return Predicate{}, p.unexpected("end of expression")
	}
	return expr, nil
}

func (p *parser) parseOr() (Predicate, error) {
	left, err := p.parseAnd()
	if err != nil {
		return Predicate{}, err
	}
	for p.current.kind == tokenOr {
		if err := p.advance(); err != nil {
			return Predicate{}, err
		}
		right, err := p.parseAnd()
		if err != nil {
			return Predicate{}, err
		}
		left = junction(left, OpOr, right, left.Start(), right.End())
	}
	return left, nil
}

func (p *parser) parseAnd() (Predicate, error) {
	left, err := p.parseNot()
	if err != nil {
		return Predicate{}, err
	}
	for p.current.kind == tokenAnd {
		if err := p.advance(); err != nil {
			return Predicate{}, err
		}
		right, err := p.parseNot()
		if err != nil {
			return Predicate{}, err
		}
		left = junction(left, OpAnd, right, left.Start(), right.End())
	}
	return left, nil
}

func (p *parser) parseNot() (Predicate, error) {
	if p.current.kind == tokenNot || p.current.kind == tokenLeftParen {
		if p.nesting == maxPredicateDepth {
			return Predicate{}, newSyntaxError(p.current.start, p.current.literal, fmt.Sprintf("expression nests deeper than %d levels", maxPredicateDepth))
		}
		p.nesting++
		defer func() { p.nesting-- }()
	}
	if p.current.kind == tokenNot {
		op := p.current
		if err := p.advance(); err != nil {
			return Predicate{}, err
		}
		right, err := p.parseNot()
		if err != nil {
			return Predicate{}, err
		}
		return negation(right, op.start, right.End()), nil
	}

	if p.current.kind == tokenLeftParen {
		if err := p.advance(); err != nil {
			return Predicate{}, err
		}
		expr, err := p.parseOr()
		if err != nil {
			return Predicate{}, err
		}
		if _, err := p.expect(tokenRightParen, "closing ')'"); err != nil {
			return Predicate{}, err
		}
		return expr, nil
	}
	return p.parsePredicate()
}

func (p *parser) parsePredicate() (Predicate, error) {
	left, err := p.parseSelector()
	if err != nil {
		return Predicate{}, err
	}
	switch p.current.kind {
	case tokenNot:
		return p.parseNotIn(left)
	case tokenEqual, tokenNotEqual, tokenLess, tokenLessEqual, tokenGreater, tokenGreaterEqual:
		return p.parseLiteralPredicate(left, p.current.kind.operator())
	case tokenIn:
		return p.parseIn(left)
	case tokenHas:
		return p.parseLiteralPredicate(left, OpHas)
	case tokenLike:
		return p.parseLiteralPredicate(left, OpLike)
	case tokenIs:
		return p.parseNullPredicate(left)
	default:
		return Predicate{}, p.unexpected("comparison, IN, HAS, LIKE, or IS")
	}
}

func (p *parser) parseNotIn(left Selector) (Predicate, error) {
	if err := p.advance(); err != nil {
		return Predicate{}, err
	}
	if _, err := p.expect(tokenIn, "IN after NOT"); err != nil {
		return Predicate{}, err
	}
	membership, err := p.parseInList(left)
	if err != nil {
		return Predicate{}, err
	}
	return negation(membership, left.Start(), membership.End()), nil
}

func (p *parser) parseLiteralPredicate(left Selector, operator Operator) (Predicate, error) {
	if err := p.advance(); err != nil {
		return Predicate{}, err
	}
	right, err := p.parseLiteral()
	if err != nil {
		return Predicate{}, err
	}
	return comparison(left, operator, right, left.Start(), right.End()), nil
}

func (p *parser) parseIn(left Selector) (Predicate, error) {
	if err := p.advance(); err != nil {
		return Predicate{}, err
	}
	return p.parseInList(left)
}

func (p *parser) parseInList(left Selector) (Predicate, error) {
	list, err := p.parseList()
	if err != nil {
		return Predicate{}, err
	}
	return membership(left, list, left.Start(), list.End()), nil
}

func (p *parser) parseNullPredicate(left Selector) (Predicate, error) {
	if err := p.advance(); err != nil {
		return Predicate{}, err
	}
	negated := p.current.kind == tokenNot
	if negated {
		if err := p.advance(); err != nil {
			return Predicate{}, err
		}
	}
	nullToken, err := p.expect(tokenNull, "NULL after IS")
	if err != nil {
		return Predicate{}, err
	}
	null := Literal{
		kind: LiteralNull, text: string(LiteralNull),
		start: nullToken.start, end: nullToken.end,
	}
	test := comparison(left, OpIs, null, left.Start(), null.End())
	if !negated {
		return test, nil
	}
	return negation(test, left.Start(), null.End()), nil
}

func (p *parser) parseSelector() (Selector, error) {
	identToken, err := p.expect(tokenIdent, "identifier")
	if err != nil {
		return Selector{}, err
	}

	left := identifier(identToken.literal, identToken.start, identToken.end)
	for p.current.kind == tokenLeftBracket {
		if err := p.advance(); err != nil {
			return Selector{}, err
		}
		index, err := p.parseLiteral()
		if err != nil {
			return Selector{}, err
		}
		if !index.IsString() && !index.IsNumber() {
			return Selector{}, newSyntaxError(index.Start(), index.text, "index must be a string or number")
		}
		closing, err := p.expect(tokenRightBracket, "closing ']'")
		if err != nil {
			return Selector{}, err
		}
		segment, err := index.pathSegment()
		if err != nil {
			return Selector{}, err
		}
		left.path = append(left.path, segment)
		left.end = closing.end
	}
	return left, nil
}

func (p *parser) parseList() (ListLiteral, error) {
	opening, err := p.expect(tokenLeftParen, "opening '('")
	if err != nil {
		return ListLiteral{}, err
	}
	if p.current.kind == tokenRightParen {
		return ListLiteral{}, newSyntaxError(p.current.start, p.current.literal, "list cannot be empty")
	}

	first, err := p.parseLiteral()
	if err != nil {
		return ListLiteral{}, err
	}
	values := []Literal{first}
	for p.current.kind == tokenComma {
		if advanceErr := p.advance(); advanceErr != nil {
			return ListLiteral{}, advanceErr
		}
		if p.current.kind == tokenRightParen {
			return ListLiteral{}, newSyntaxError(p.current.start, p.current.literal, "trailing comma in list")
		}
		value, parseLiteralErr := p.parseLiteral()
		if parseLiteralErr != nil {
			return ListLiteral{}, parseLiteralErr
		}
		values = append(values, value)
	}

	closing, err := p.expect(tokenRightParen, "closing ')'")
	if err != nil {
		return ListLiteral{}, err
	}
	return newList(values, opening.start, closing.end), nil
}

func (p *parser) parseLiteral() (Literal, error) {
	kind, ok := p.current.kind.literalKind()
	if !ok {
		return Literal{}, p.unexpected("string, number, or boolean literal")
	}
	current := p.current
	if err := p.advance(); err != nil {
		return Literal{}, err
	}
	return Literal{
		kind: kind, text: current.literal,
		start: current.start, end: current.end,
	}, nil
}

func (p *parser) expect(kind tokenKind, expected string) (lexeme, error) {
	if p.current.kind != kind {
		return lexeme{}, p.unexpected(expected)
	}
	current := p.current
	if err := p.advance(); err != nil {
		return lexeme{}, err
	}
	return current, nil
}

func (p *parser) advance() error {
	next, err := p.scanner.next()
	if err != nil {
		return err
	}
	p.current = next
	return nil
}

func (p *parser) unexpected(expected string) error {
	literal := p.current.literal
	if p.current.kind == tokenEOF {
		literal = tokenEOF.string()
	}
	return newSyntaxError(
		p.current.start,
		literal,
		fmt.Sprintf("expected %s, got %s", expected, literal),
	)
}
