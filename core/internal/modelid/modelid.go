package modelid

import (
	"errors"
	"strings"
	"unicode/utf8"
)

func Validate(id string) error {
	if !utf8.ValidString(id) {
		return errors.New("model must be valid UTF-8")
	}
	if id != "" && strings.TrimSpace(id) != id {
		return errors.New("model must not have surrounding whitespace")
	}
	return nil
}

func RequireResolved(id string) error {
	if id == "" {
		return errors.New("model is required in defaults or request options")
	}
	return nil
}
