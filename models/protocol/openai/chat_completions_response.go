package openai

import (
	"encoding/json"
	"encoding/json/jsontext"

	corechat "github.com/Tangerg/scope/core/chat"
)

const (
	finishReasonStop          = "stop"
	finishReasonLength        = "length"
	finishReasonContentFilter = "content_filter"
	finishReasonToolCalls     = "tool_calls"
)

func normalizeFinishReason(reason string) corechat.FinishReason {
	switch reason {
	case "":
		return ""
	case finishReasonStop:
		return corechat.FinishReasonStop
	case finishReasonLength:
		return corechat.FinishReasonLength
	case finishReasonToolCalls:
		return corechat.FinishReasonToolCalls
	case finishReasonContentFilter:
		return corechat.FinishReasonContentFilter
	default:
		return corechat.FinishReasonOther
	}
}

func exactProviderResponse(raw string, fallback any) any {
	if jsontext.Value([]byte(raw)).IsValid() {
		return json.RawMessage(raw)
	}
	return fallback
}
