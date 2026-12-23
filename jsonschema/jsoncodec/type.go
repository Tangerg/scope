package jsoncodec

import "reflect"

// IndirectType returns the type beneath any number of pointers, or nil for a
// pointer type that points only to itself.
func IndirectType(t reflect.Type) reflect.Type {
	seen := make(map[reflect.Type]bool)
	for t != nil && t.Kind() == reflect.Pointer {
		if seen[t] {
			return nil
		}
		seen[t] = true
		t = t.Elem()
	}
	return t
}
