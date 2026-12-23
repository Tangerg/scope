package bedrock

import (
	jsonv2 "encoding/json/v2"

	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/document"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"

	corechat "github.com/Tangerg/scope/core/chat"
)

func marshalProtocolJSON(value any) ([]byte, error) {
	return jsonv2.Marshal(value, jsonv2.Deterministic(true),
		jsonv2.WithMarshalers(jsonv2.MarshalFunc(document.Interface.MarshalSmithyDocument)))
}

func mapProtocolStopReason(reason types.StopReason) corechat.FinishReason {
	switch reason {
	case types.StopReasonEndTurn, types.StopReasonStopSequence:
		return corechat.FinishReasonStop
	case types.StopReasonMaxTokens, types.StopReasonModelContextWindowExceeded:
		return corechat.FinishReasonLength
	case types.StopReasonToolUse:
		return corechat.FinishReasonToolCalls
	case types.StopReasonContentFiltered, types.StopReasonGuardrailIntervened:
		return corechat.FinishReasonContentFilter
	default:
		return corechat.FinishReasonOther
	}
}

func mapProtocolUsage(usage *types.TokenUsage) *corechat.Usage {
	if usage == nil || usage.InputTokens == nil || usage.OutputTokens == nil {
		return nil
	}
	result := corechat.Usage{OutputTokens: int64(*usage.OutputTokens)}

	uncached := int64(*usage.InputTokens)
	var cacheRead, cacheWrite int64
	if usage.CacheReadInputTokens != nil {
		cacheRead = int64(*usage.CacheReadInputTokens)
		result.CacheReadInputTokens = &cacheRead
	}
	if usage.CacheWriteInputTokens != nil {
		cacheWrite = int64(*usage.CacheWriteInputTokens)
		result.CacheWriteInputTokens = &cacheWrite
	}
	result.InputTokens = protocolTotalInputTokens(uncached, cacheRead, cacheWrite)
	return &result
}

// Converse's inputTokens leaves out cached tokens.
func protocolTotalInputTokens(uncached, cacheRead, cacheWrite int64) int64 {
	return uncached + cacheRead + cacheWrite
}
