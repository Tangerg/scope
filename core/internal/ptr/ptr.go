package ptr

func Clone[T any](value *T) *T {
	if value == nil {
		return nil
	}
	return new(*value)
}
