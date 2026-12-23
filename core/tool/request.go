package tool

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

var ErrInvalidRequest = errors.New("tool: invalid request")

// Request is an untrusted proposal to call a tool.
type Request struct {
	Name      string
	Arguments string
}

func (r Request) Validate() error {
	if r.Name == "" || !utf8.ValidString(r.Name) || !utf8.ValidString(r.Arguments) {
		return fmt.Errorf("%w: name must be non-empty and name and arguments must be valid UTF-8", ErrInvalidRequest)
	}
	return nil
}

// Input returns the arguments as a JSON document. Providers send blank
// arguments for a call without parameters; they become the empty object.
func (r Request) Input() string {
	if strings.TrimSpace(r.Arguments) == "" {
		return "{}"
	}
	return r.Arguments
}
