package toolresult

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/core/tool"
)

func Classify(operation string, response any, cause error, correctable ...error) error {
	diagnostic := fmt.Errorf("%s: %w", operation, cause)
	if _, definite := tool.ClassifyFailure(diagnostic); definite {
		return diagnostic
	}
	if _, observed := tool.ClassifyCallError(diagnostic); observed {
		return diagnostic
	}
	if slices.ContainsFunc(correctable, func(target error) bool { return tool.IsCallCause(cause, target) }) {
		failure, err := tool.NewFailure(tool.FailureConfig{Kind: tool.FailureKindFailed, Cause: diagnostic, Output: tool.NewTextOutput(cause.Error())})
		if err != nil {
			return errors.Join(diagnostic, err)
		}
		return failure
	}
	encoded, err := jsonv2.Marshal(response)
	if err != nil {
		return errors.Join(diagnostic, fmt.Errorf("encode execution evidence: %w", err))
	}
	evidence, err := tool.NewJSONOutput(encoded)
	if err != nil {
		return errors.Join(diagnostic, fmt.Errorf("build execution evidence: %w", err))
	}
	callErr, err := tool.NewCallError(tool.CallErrorConfig{Cause: diagnostic, Evidence: evidence})
	if err != nil {
		return errors.Join(diagnostic, err)
	}
	return callErr
}
