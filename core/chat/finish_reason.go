package chat

import "slices"

// FinishReason explains why generation stopped. Every [Response] has one. A
// [ResponseDelta] has one only when it ends the generation.
type FinishReason string

const (
	// FinishReasonStop means the model stopped by itself or at one of the
	// caller's stop sequences. The output is complete.
	FinishReasonStop FinishReason = "stop"
	// FinishReasonLength means the output is incomplete and the caller may
	// continue it: a token limit was reached, or the provider paused the
	// generation.
	FinishReasonLength    FinishReason = "length"
	FinishReasonToolCalls FinishReason = "tool_calls"
	// FinishReasonContentFilter means provider policy withheld or cut short the
	// output. A model that declines by itself reports FinishReasonRefusal.
	FinishReasonContentFilter FinishReason = "content_filter"
	FinishReasonRefusal       FinishReason = "refusal"
	// FinishReasonOther is an outcome without a portable match, such as a
	// malformed tool call. It never stands for truncation or a policy stop.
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
