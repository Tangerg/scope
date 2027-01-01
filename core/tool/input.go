package tool

import (
	"fmt"
)

// InputValidatingTool is a [Tool] with input rules that JSON Schema cannot
// express.
type InputValidatingTool interface {
	// InputValidator returns nil when the schema is the whole contract. The
	// function must be deterministic, bounded, free of side effects, and safe
	// for concurrent use. It neither changes nor keeps its argument, and it
	// does not capture the tool. It returns an [InputRejection] for input that
	// the model can correct; any other error, and a panic, is a defect of the
	// validator.
	InputValidator() func([]byte) error
}

func validatorOf(executable Tool) (validator func([]byte) error, err error) {
	defer sealValidation(&err)
	declaration, found := As[InputValidatingTool](executable)
	if !found {
		return nil, nil
	}
	return declaration.InputValidator(), nil
}

// Only a deliberate rejection may reach the model. Keep other causes private.
func sealValidation(err *error) {
	if recovered := recover(); recovered != nil {
		*err = &InputValidationError{cause: &InputValidationPanicError{Value: recovered}}
		return
	}
	if *err == nil {
		return
	}
	if rejection, public := ClassifyInputRejection(*err); public {
		*err = rejection
		return
	}
	*err = &InputValidationError{cause: *err}
}

// InputValidationPanicError is a recovered panic of an input validator. It is
// the cause of an [InputValidationError].
type InputValidationPanicError struct{ Value any }

func (i *InputValidationPanicError) Error() string {
	return fmt.Sprintf("tool: input validation panicked: %v", i.Value)
}

func (i *InputValidationPanicError) Unwrap() error {
	cause, _ := i.Value.(error)
	return cause
}
