package fs

import (
	"errors"
	"fmt"
	iofs "io/fs"

	toolcontract "github.com/Tangerg/scope/core/tool"
)

// correctableLookups are the read, glob, and grep outcomes a model can fix by
// changing its arguments. The model sees the reason and the path it supplied,
// never the wrapped error, which can name host paths. Any other error stays a
// backend fault that the Binding settles without detail.
var correctableLookups = []struct {
	target error
	reason string
}{
	{iofs.ErrNotExist, "no such file or directory"},
	{iofs.ErrPermission, "permission denied"},
	{ErrPathOutsideRoot, "path is outside the workspace root"},
	{ErrBinaryFile, "file appears to be binary; only text files are supported"},
	{ErrFileTooLarge, "file exceeds the read size limit"},
	{ErrEmptyPath, "path must not be empty"},
	{ErrEmptyPattern, "pattern must not be empty"},
}

// lookupError keeps a definite failure the backend already established, since
// the backend owns that outcome and its text.
func lookupError(operation, path string, cause error) error {
	if _, definite := toolcontract.ClassifyFailure(cause); definite {
		return cause
	}
	reason, correctable := lookupReason(cause)
	cause = fmt.Errorf("%s: %w", operation, cause)
	if !correctable {
		return cause
	}
	if path != "" {
		reason += ": " + path
	}
	failure, err := toolcontract.NewFailure(toolcontract.FailureConfig{
		Kind: toolcontract.FailureKindFailed, Cause: cause, Output: toolcontract.NewTextOutput(reason),
	})
	if err != nil {
		return errors.Join(cause, err)
	}
	return failure
}

func lookupReason(cause error) (string, bool) {
	if invalid, ok := errors.AsType[invalidInput](cause); ok {
		return invalid.reason, true
	}
	if line := LineNumber(cause); line > 0 {
		return fmt.Sprintf("line %d exceeds the read line limit", line), true
	}
	for _, lookup := range correctableLookups {
		if errors.Is(cause, lookup.target) {
			return lookup.reason, true
		}
	}
	return "", false
}
