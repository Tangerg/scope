package document

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// SourceName names an original. The empty name stands for an anonymous one.
type SourceName string

func (s SourceName) Validate() error {
	if !validProvenanceText(string(s)) {
		return fmt.Errorf("%w: invalid source name", ErrInvalidDocument)
	}
	return nil
}

func validProvenanceText(value string) bool {
	return value == "" || (utf8.ValidString(value) && strings.TrimSpace(value) != "")
}
