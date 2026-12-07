package openai

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/openai/openai-go/v4/responses"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
)

func responsesTerminalDelta(response *responses.Response, extensionKey string, identity streamIdentity) (*corechat.ResponseDelta, error) {
	if response == nil {
		return nil, fmt.Errorf("%w: openai responses: nil response", corechat.ErrInvalidResponse)
	}
	finishReason, err := responsesFinishReason(response)
	if err != nil {
		return nil, err
	}
	metadata := identity.metadata()
	metadata.NativeFinishReason = responsesNativeFinishReason(response)
	metadata.Usage, err = responsesUsage(response.Usage)
	if err != nil {
		return nil, err
	}
	if err := metadata.Extra.Set(extensionKey, json.RawMessage(response.RawJSON())); err != nil {
		return nil, fmt.Errorf("openai responses: preserve native response: %w", err)
	}
	delta := &corechat.ResponseDelta{FinishReason: finishReason, Metadata: metadata}
	if err := delta.Validate(); err != nil {
		return nil, err
	}
	return delta, nil
}

// An incomplete response names why in its incomplete details; every other
// terminal response is named by its status alone.
func responsesNativeFinishReason(response *responses.Response) string {
	if response.Status == responses.ResponseStatusIncomplete {
		return response.IncompleteDetails.Reason
	}
	return string(response.Status)
}

func responsesFinishReason(response *responses.Response) (corechat.FinishReason, error) {
	switch response.Status {
	case responses.ResponseStatusFailed:
		return "", &invocation.Failure{Kind: invocation.FailureFailed, Cause: fmt.Errorf("openai responses: failed: %s: %s", response.Error.Code, response.Error.Message)}
	case responses.ResponseStatusCancelled:
		return "", &invocation.Failure{Kind: invocation.FailureFailed, Cause: errors.New("openai responses: response was canceled")}
	case responses.ResponseStatusIncomplete:
		switch response.IncompleteDetails.Reason {
		// Both are limits that cut the output short, which Core's Other must not
		// hide.
		case responsesIncompleteMaxTokens, responsesIncompleteMaxMessages:
			return corechat.FinishReasonLength, nil
		case responsesIncompleteFiltered:
			return corechat.FinishReasonContentFilter, nil
		default:
			return corechat.FinishReasonOther, nil
		}
	case responses.ResponseStatusCompleted:
	default:
		return "", fmt.Errorf("%w: openai responses: nonterminal or unknown status %q", corechat.ErrInvalidResponse, response.Status)
	}
	finishReason := corechat.FinishReasonStop
	for _, item := range response.Output {
		switch item.Type {
		case responsesItemTypeFunctionCall:
			finishReason = corechat.FinishReasonToolCalls
		case responsesSearchCall:
			if item.Execution == responsesSearchClient {
				finishReason = corechat.FinishReasonToolCalls
			}
		case responsesItemTypeMessage:
			for _, content := range item.AsMessage().Content {
				if content.Type == responsesContentTypeRefusal {
					return corechat.FinishReasonRefusal, nil
				}
			}
		}
	}
	return finishReason, nil
}
