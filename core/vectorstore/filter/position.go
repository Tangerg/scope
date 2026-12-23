package filter

import "strconv"

// Position is a line and column of a parsed expression. It is zero in an
// expression built with functions.
type Position struct {
	Line   int
	Column int
}

func (p Position) String() string {
	return strconv.Itoa(p.Line) + ":" + strconv.Itoa(p.Column)
}
