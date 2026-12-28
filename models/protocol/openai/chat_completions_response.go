package openai

import (
	"encoding/json"
	"encoding/json/jsontext"

	"github.com/Tangerg/scope/core/chat"
)

const (
	finishReasonStop          = "stop"
	finishReasonLength        = "length"
	finishReasonContentFilter = "content_filter"
	finishReasonToolCalls     = "tool_calls"
)

func normalizeFinishReason(reason string) chat.FinishReason {
	switch reason {
	case "":
		return ""
	case finishReasonStop:
		return chat.FinishReasonStop
	case finishReasonLength:
		return chat.FinishReasonLength
	case finishReasonToolCalls:
		return chat.FinishReasonToolCalls
	case finishReasonContentFilter:
		return chat.FinishReasonContentFilter
	default:
		return chat.FinishReasonOther
	}
}

func exactProviderResponse(raw string, fallback any) any {
	if jsontext.Value([]byte(raw)).IsValid() {
		return json.RawMessage(raw)
	}
	return fallback
}
