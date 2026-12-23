package tool

// InputValidationError reports a defect of an input validator, not of the
// input. Neither errors.Is nor errors.As finds its cause.
type InputValidationError struct{ cause error }

func (*InputValidationError) Error() string { return "tool: input validation failed" }

func (i *InputValidationError) Cause() error {
	if i == nil {
		return nil
	}
	return i.cause
}
