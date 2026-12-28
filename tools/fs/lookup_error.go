package fs

import (
	"errors"
	"fmt"
	"io/fs"

	"github.com/Tangerg/scope/core/tool"
)

var correctableLookups = []struct {
	target error
	reason string
}{
	{fs.ErrNotExist, "no such file or directory"},
	{fs.ErrPermission, "permission denied"},
	{ErrPathOutsideRoot, "path is outside the workspace root"},
	{ErrBinaryFile, "file appears to be binary; only text files are supported"},
	{ErrFileTooLarge, "file exceeds the read size limit"},
	{ErrEmptyPath, "path must not be empty"},
	{ErrEmptyPattern, "pattern must not be empty"},
}

func lookupError(operation, path string, cause error) error {
	reason, correctable := lookupReason(cause)
	cause = fmt.Errorf("%s: %w", operation, cause)
	if !correctable {
		return cause
	}
	if path != "" {
		reason += ": " + path
	}
	failure, err := tool.NewFailure(tool.FailureConfig{
		Kind: tool.FailureKindFailed, Cause: cause, Output: tool.NewTextOutput(reason),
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
