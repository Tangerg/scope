package run

import "errors"

type callbackError struct {
	cause          error
	message        string
	panicked       bool
	step           Failure
	appendConflict bool
}

func (c *callbackError) Error() string { return c.message }
func (c *callbackError) Unwrap() error { return c.cause }

func sealCallbackError(err error) error {
	if err == nil {
		return nil
	}
	_, panicked := errors.AsType[*CallbackPanicError](err)
	c := &callbackError{cause: err, message: err.Error(), panicked: panicked}
	c.step, _ = StepFailure(err)
	c.appendConflict = isAppendConflict(err)
	return c
}

func callbackPanic(operation string, value any) error {
	cause := &CallbackPanicError{Operation: operation, Value: value}
	return &callbackError{cause: cause, message: cause.Error(), panicked: true}
}

func invokeCallback[T any](operation string, call func() (T, error)) (value T, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			var zero T
			value, err = zero, callbackPanic(operation, recovered)
		}
	}()
	value, err = call()
	if err != nil {
		var zero T
		return zero, sealCallbackError(err)
	}
	return value, nil
}

func invokeCallbackErr(operation string, call func() error) error {
	_, err := invokeCallback(operation, func() (struct{}, error) { return struct{}{}, call() })
	return err
}

func isAppendConflict(err error) bool {
	if sealed, ok := errors.AsType[*callbackError](err); ok {
		return sealed.appendConflict
	}
	return errors.Is(err, ErrPositionConflict) || errors.Is(err, ErrEpochConflict)
}
