package parser

import (
	"fmt"
)

// recoverTo turns a parser panic into its error. A panic without one reports
// malformed input.
func recoverTo(err *error, reset func()) {
	if r := recover(); r != nil {
		reset()
		if cause, ok := r.(error); ok {
			*err = cause
		} else {
			*err = fmt.Errorf("malformed PDF: %v", r)
		}
	}
}
