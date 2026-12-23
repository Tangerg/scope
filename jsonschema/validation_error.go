package jsonschema

import (
	"errors"
	"strings"

	validation "github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

var (
	reasonPrinter = message.NewPrinter(language.English)
	pointerEscape = strings.NewReplacer("~", "~0", "/", "~1")
)

// ValidationError reports how a value fails its schema. It is an
// [ErrValidation]. For invalid JSON it also wraps the error of the decoder.
type ValidationError struct {
	reasons []string
	syntax  error
}

func instanceSyntaxError(err error) error {
	if err == nil {
		return nil
	}
	return &ValidationError{reasons: []string{"value is not valid JSON: " + err.Error()}, syntax: err}
}

func newValidationError(err error) error {
	failed, ok := errors.AsType[*validation.ValidationError](err)
	if !ok {
		return &ValidationError{reasons: []string{err.Error()}}
	}
	var reasons []string
	var collect func(*validation.ValidationError)
	collect = func(failure *validation.ValidationError) {
		if len(failure.Causes) > 0 {
			for _, cause := range failure.Causes {
				collect(cause)
			}
			return
		}
		if _, wrapper := failure.ErrorKind.(*kind.Schema); wrapper {
			return
		}
		reason := failure.ErrorKind.LocalizedString(reasonPrinter)
		if len(failure.InstanceLocation) > 0 {
			reason = instancePointer(failure.InstanceLocation) + ": " + reason
		}
		reasons = append(reasons, reason)
	}
	collect(failed)
	if len(reasons) == 0 {
		reasons = []string{failed.Error()}
	}
	return &ValidationError{reasons: reasons}
}

func instancePointer(tokens []string) string {
	var pointer strings.Builder
	for _, token := range tokens {
		pointer.WriteByte('/')
		pointer.WriteString(pointerEscape.Replace(token))
	}
	return pointer.String()
}

// Reasons returns a copy of the messages, one for each violated keyword, each
// with the JSON Pointer of the value it is about.
func (v *ValidationError) Reasons() []string { return append([]string(nil), v.reasons...) }

func (v *ValidationError) Error() string {
	return ErrValidation.Error() + ": " + strings.Join(v.reasons, "; ")
}

func (*ValidationError) Is(target error) bool { return target == ErrValidation }

func (v *ValidationError) Unwrap() error { return v.syntax }
