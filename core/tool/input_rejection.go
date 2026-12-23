package tool

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/internal/errscope"
)

var ErrInvalidInputRejection = errors.New("tool: invalid input rejection")

type InputRejectionConfig struct {
	Message string
	Cause   error
}

// InputRejection reports input that the model can correct. The model sees its
// message. Its cause is for diagnostics, and neither errors.Is nor errors.As
// finds it.
type InputRejection struct {
	message string
	cause   error
}

func NewInputRejection(config InputRejectionConfig) (*InputRejection, error) {
	if strings.TrimSpace(config.Message) == "" || !utf8.ValidString(config.Message) {
		return nil, fmt.Errorf("%w: message must be nonempty UTF-8", ErrInvalidInputRejection)
	}
	if config.Cause != nil && lo.IsNil(config.Cause) {
		return nil, fmt.Errorf("%w: cause is typed nil", ErrInvalidInputRejection)
	}
	return &InputRejection{message: config.Message, cause: config.Cause}, nil
}

func (i *InputRejection) Validate() error {
	if i == nil || i.message == "" {
		return ErrInvalidInputRejection
	}
	return nil
}

func (i *InputRejection) Error() string {
	if i == nil || i.message == "" {
		return ErrInvalidInputRejection.Error()
	}
	return i.message
}

func (i *InputRejection) Message() string {
	if i == nil {
		return ""
	}
	return i.message
}

func (i *InputRejection) Cause() error {
	if i == nil {
		return nil
	}
	return i.cause
}

func (i *InputRejection) Is(target error) bool {
	return i.Validate() == nil && target == ErrInvalidInvocation
}

// ClassifyInputRejection returns the InputRejection that err wraps. It does not
// look inside an error that joins several others.
func ClassifyInputRejection(err error) (*InputRejection, bool) {
	rejection, found := errscope.Find[*InputRejection](err)
	if !found || rejection.Validate() != nil {
		return nil, false
	}
	return rejection, true
}

func rejectInput(message string, cause error) error {
	rejection, err := NewInputRejection(InputRejectionConfig{Message: message, Cause: cause})
	if err != nil {
		return &InputValidationError{cause: err}
	}
	return rejection
}
