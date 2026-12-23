package registration

import "github.com/Tangerg/go-sdk/jsonrpc"

// CallFailure is the error of a call that has no result. The SDK sends Public
// to the client, and a receiving middleware can unwrap Cause.
type CallFailure struct {
	Public *jsonrpc.Error
	Cause  error
}

func NoResult(cause error) *CallFailure {
	return &CallFailure{
		Public: &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "tool call did not produce a valid result"},
		Cause:  cause,
	}
}

func (c *CallFailure) Error() string { return c.Public.Error() }

func (c *CallFailure) Unwrap() []error { return []error{c.Public, c.Cause} }
