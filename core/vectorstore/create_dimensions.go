package vectorstore

import "fmt"

// CreateDimensions asks a store constructor to create a missing table for
// vectors of this width; an existing table must declare the same width. Zero
// only opens an existing table.
type CreateDimensions int

func (c CreateDimensions) Validate() error {
	if c < 0 {
		return fmt.Errorf("%w: create dimensions must not be negative", ErrIncompatibleSpace)
	}
	return nil
}

// Width returns the width of a table to create, and false when c is zero.
func (c CreateDimensions) Width() (int, bool) { return int(c), c > 0 }

// Admit rejects an opened table that declares a width other than the requested
// one.
func (c CreateDimensions) Admit(declared int) error {
	if c > 0 && declared != int(c) {
		return fmt.Errorf("%w: table declares %d dimensions, not %d", ErrIncompatibleSpace, declared, c)
	}
	return nil
}
