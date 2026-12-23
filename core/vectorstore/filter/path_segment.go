package filter

// PathSegment is one step of a [Selector]: a key selects a member of an object,
// and an index an element of an array. Neither stands in for the other, so a
// compiler must not render an index as a key.
type PathSegment struct {
	key     string
	index   uint64
	isIndex bool
}

// Key returns the name of the member, and false for an index.
func (p PathSegment) Key() (string, bool) {
	return p.key, !p.isIndex
}

// Index returns the zero-based index, at most math.MaxInt64, and false for a
// key.
func (p PathSegment) Index() (uint64, bool) {
	return p.index, p.isIndex
}
