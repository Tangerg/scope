package enum

const invalidName = "invalid"

type vocabulary interface {
	~string
	Valid() bool
}

func String[T vocabulary](value T) string {
	if !value.Valid() {
		return invalidName
	}
	return string(value)
}
