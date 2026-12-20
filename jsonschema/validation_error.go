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

// ValidationError reports why an instance fails its schema: one reason per
// violated keyword, located by the instance's JSON Pointer, without the
// schema locations a caller cannot act on.
type ValidationError struct {
	reasons []string
	cause   error
}

func instanceSyntaxError(err error) error {
	if err == nil {
		return nil
	}
	return &ValidationError{reasons: []string{"value is not valid JSON: " + err.Error()}, cause: err}
}

func newValidationError(err error) error {
	failed, ok := errors.AsType[*validation.ValidationError](err)
	if !ok {
		return &ValidationError{reasons: []string{err.Error()}, cause: err}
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
	return &ValidationError{reasons: reasons, cause: err}
}

func instancePointer(tokens []string) string {
	var pointer strings.Builder
	for _, token := range tokens {
		pointer.WriteByte('/')
		pointer.WriteString(pointerEscape.Replace(token))
	}
	return pointer.String()
}

// Reasons lists the violations in schema evaluation order.
func (v *ValidationError) Reasons() []string { return append([]string(nil), v.reasons...) }

func (v *ValidationError) Error() string {
	return ErrValidation.Error() + ": " + strings.Join(v.reasons, "; ")
}

func (v *ValidationError) Unwrap() []error { return []error{ErrValidation, v.cause} }
