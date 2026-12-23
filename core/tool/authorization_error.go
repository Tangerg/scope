package tool

import "fmt"

// AuthorizationError reports that a policy reached no decision, so the tool did
// not run.
type AuthorizationError struct {
	name  string
	cause error
}

func (a *AuthorizationError) Error() string {
	if a == nil || a.name == "" {
		return "tool: authorization failed"
	}
	return fmt.Sprintf("tool: authorization for %q failed", a.name)
}

// Cause returns the policy's error, which neither Error nor errors.Is nor
// errors.As reveals.
func (a *AuthorizationError) Cause() error {
	if a == nil {
		return nil
	}
	return a.cause
}
