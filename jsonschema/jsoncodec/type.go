package jsoncodec

import "reflect"

// IndirectType returns the record or value type beneath a JSON destination's
// pointers. It returns nil if no such type exists, as in type Loop *Loop.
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
