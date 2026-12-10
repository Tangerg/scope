package toolresult

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/core/tool"
)

// Classify projects a backend error into the Tool outcome it establishes. An
// outcome or evidence the backend attached wins. An error matching one of the
// correctable sentinels is one the model can fix by changing its arguments, so
// it becomes a definite failure the model sees, unless an outcome is joined
// beside it. Any other error stays uncertain and carries the typed response as
// execution evidence, even when that response acknowledges some effects.
func Classify(operation string, response any, cause error, correctable ...error) error {
	diagnostic := fmt.Errorf("%s: %w", operation, cause)
	if _, definite := tool.ClassifyFailure(diagnostic); definite {
		return diagnostic
	}
	if callErr, ok := errors.AsType[*tool.CallError](diagnostic); ok {
		if err := callErr.Validate(); err != nil {
			return errors.Join(diagnostic, err)
		}
		return diagnostic
	}
	_, joined := errors.AsType[*tool.Failure](diagnostic)
	if !joined && slices.ContainsFunc(correctable, func(target error) bool { return errors.Is(cause, target) }) {
		// The model reads the reason alone; the operation stays in diagnostics.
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
