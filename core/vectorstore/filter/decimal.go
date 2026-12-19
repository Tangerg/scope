package filter

import (
	"cmp"
	"math/big"
	"strings"
)

// The decimal point is measured from the first significant digit. Keeping
// the explicit exponent separate avoids expanding a short input such as
// 1e1000000, and ordinary integers need no arbitrary-precision arithmetic.
type decimal struct {
	digits   string
	exponent string
	position int
	negative bool
}

// Both inputs come from an admitted JSON number or a validated filter literal.
func compareDecimals(left, right string) int {
	if left == right {
		return 0
	}
	return parseDecimal(left).compare(parseDecimal(right))
}

func parseDecimal(text string) decimal {
	var d decimal
	text, d.negative = strings.CutPrefix(text, "-")
	if index := strings.IndexAny(text, "eE"); index >= 0 {
		d.exponent = text[index+1:]
		text = text[:index]
	}
	integer, fraction, _ := strings.Cut(text, ".")
	digits := integer + fraction
	significant := strings.TrimLeft(digits, "0")
	if significant == "" {
		return decimal{}
	}
	d.position = len(significant) - len(fraction)
	d.digits = strings.TrimRight(significant, "0")
	return d
}

func (d decimal) sign() int {
	if d.digits == "" {
		return 0
	}
	if d.negative {
		return -1
	}
	return 1
}

func (d decimal) compare(other decimal) int {
	if order := cmp.Compare(d.sign(), other.sign()); order != 0 {
		return order
	}
	order := cmp.Compare(d.position, other.position)
	if d.exponent != "" || other.exponent != "" {
		order = d.expandedPosition().Cmp(other.expandedPosition())
	}
	if order == 0 {
		order = strings.Compare(d.digits, other.digits)
	}
	if d.negative {
		return -order
	}
	return order
}

func (d decimal) expandedPosition() *big.Int {
	position := big.NewInt(int64(d.position))
	if d.exponent != "" {
		var exponent big.Int
		exponent.SetString(d.exponent, 10)
		position.Add(position, &exponent)
	}
	return position
}
