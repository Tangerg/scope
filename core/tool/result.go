package tool

import (
	"errors"
	"fmt"
)

var ErrInvalidResult = errors.New("tool: invalid result")

// Result is a completed output or a request for external input, never both. The
// zero value is a completed call with an empty output.
type Result struct {
	Output       Output
	InputRequest *InputRequest
}

func (r Result) Validate() error {
	if err := r.Output.Validate(); err != nil {
		return err
	}
	if r.InputRequest == nil {
		return nil
	}
	if !r.InputRequest.Valid() || len(r.Output.Content) != 0 || len(r.Output.Details) != 0 {
		return fmt.Errorf("%w: input request must be valid and exclude output", ErrInvalidResult)
	}
	return nil
}
