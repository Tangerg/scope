package chat

import (
	"errors"
	"strings"
	"unicode/utf8"
)

// ReasoningEffort is a level from the selected model's own vocabulary, which
// its provider checks. The empty value selects the model's default.
type ReasoningEffort string

func (r ReasoningEffort) Validate() error {
	if !utf8.ValidString(string(r)) {
		return errors.New("reasoning effort must be valid UTF-8")
	}
	if r != ReasoningEffort(strings.TrimSpace(string(r))) {
		return errors.New("reasoning effort must not have surrounding whitespace")
	}
	return nil
}
