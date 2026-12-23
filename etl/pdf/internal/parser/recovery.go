package parser

import (
	"fmt"
)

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
