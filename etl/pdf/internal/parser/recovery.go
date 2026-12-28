package parser

import "fmt"

// recoverTo turns a panic of the parser into an error. A string describes
// malformed input; an error already says what it reports.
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
