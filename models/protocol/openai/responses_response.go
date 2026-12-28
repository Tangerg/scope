package openai

import (
	"encoding/json"
	"fmt"

	"github.com/openai/openai-go/v4/responses"

	"github.com/Tangerg/scope/core/chat"
)

func responsesTerminalDelta(response *responses.Response, extensionKey string, identity streamIdentity) (*chat.ResponseDelta, error) {
	if response == nil {
		return nil, fmt.Errorf("%w: openai: responses: nil response", chat.ErrInvalidResponse)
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
		return nil, fmt.Errorf("openai: responses: preserve native response: %w", err)
	}
	delta := &chat.ResponseDelta{FinishReason: finishReason, Metadata: metadata}
	if err := delta.Validate(); err != nil {
		return nil, err
	}
	return delta, nil
}

func responsesNativeFinishReason(response *responses.Response) string {
	if response.Status == responses.ResponseStatusIncomplete {
		return response.IncompleteDetails.Reason
	}
	return string(response.Status)
}

func responsesFinishReason(response *responses.Response) (chat.FinishReason, error) {
	switch response.Status {
	case responses.ResponseStatusIncomplete:
		switch response.IncompleteDetails.Reason {
		case responsesIncompleteMaxTokens, responsesIncompleteMaxMessages:
			return chat.FinishReasonLength, nil
		case responsesIncompleteFiltered:
			return chat.FinishReasonContentFilter, nil
		default:
			return chat.FinishReasonOther, nil
		}
	case responses.ResponseStatusCompleted:
	default:
		return "", fmt.Errorf("%w: openai: responses: nonterminal or unknown status %q", chat.ErrInvalidResponse, response.Status)
	}
	finishReason := chat.FinishReasonStop
	for _, item := range response.Output {
		switch item.Type {
		case responsesItemTypeFunctionCall:
			finishReason = chat.FinishReasonToolCalls
		case responsesSearchCall:
			if item.Execution == responsesSearchClient {
				finishReason = chat.FinishReasonToolCalls
			}
		case responsesItemTypeMessage:
			for _, content := range item.AsMessage().Content {
				if content.Type == responsesContentTypeRefusal {
					return chat.FinishReasonRefusal, nil
				}
			}
		}
	}
	return finishReason, nil
}
