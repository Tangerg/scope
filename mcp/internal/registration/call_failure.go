package registration

import "github.com/Tangerg/go-sdk/jsonrpc"

// CallFailure is what a served tool returns for a call that failed without a
// result. The SDK sends the client the code and text of Public; Cause is for a
// receiving middleware of the Host, which can unwrap it.
type CallFailure struct {
	Public *jsonrpc.Error
	Cause  error
}

// NoResult reports a call whose handler could not produce a result.
func NoResult(cause error) *CallFailure {
	return &CallFailure{
		Public: &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "tool call did not produce a valid result"},
		Cause:  cause,
	}
}

func (c *CallFailure) Error() string { return c.Public.Error() }

func (c *CallFailure) Unwrap() []error { return []error{c.Public, c.Cause} }
