package chat

import "slices"

// FinishReason explains why generation stopped. Complete outputs require a
// non-empty value; ResponseDelta uses the empty value before termination.
type FinishReason string

// Adapters classify the outcome using these reasons and preserve the
// provider's own reason in ResponseMetadata.NativeFinishReason.
const (
	// FinishReasonStop means the model reached a natural stop condition,
	// including one of the caller's stop sequences. The output is complete.
	FinishReasonStop FinishReason = "stop"
	// FinishReasonLength means incomplete output that the caller may continue,
	// including token limits and provider pauses requiring another request.
	FinishReasonLength    FinishReason = "length"
	FinishReasonToolCalls FinishReason = "tool_calls"
	// FinishReasonContentFilter means provider policy withheld or cut short
	// generated content; FinishReasonRefusal means the model declined the request.
	FinishReasonContentFilter FinishReason = "content_filter"
	FinishReasonRefusal       FinishReason = "refusal"
	// FinishReasonOther is a terminal outcome without a portable match, such as
	// a malformed tool call. It must not hide truncation or policy stops.
	FinishReasonOther FinishReason = "other"
)

func (FinishReason) JSONSchemaEnum() []string {
	return []string{
		string(FinishReasonStop),
		string(FinishReasonLength),
		string(FinishReasonToolCalls),
		string(FinishReasonContentFilter),
		string(FinishReasonRefusal),
		string(FinishReasonOther),
	}
}

func (f FinishReason) String() string { return string(f) }

func (f FinishReason) Valid() bool { return slices.Contains(f.JSONSchemaEnum(), string(f)) }
