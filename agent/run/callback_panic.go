package run

import "fmt"

// CallbackPanicError reports a panic in a callback the Host supplied. Operation
// names the callback, and Unwrap returns Value if it is an error.
type CallbackPanicError struct {
	Operation string
	Value     any
}

func (c *CallbackPanicError) Error() string {
	return fmt.Sprintf("run: %s panicked: %v", c.Operation, c.Value)
}

func (c *CallbackPanicError) Unwrap() error {
	cause, _ := c.Value.(error)
	return cause
}
