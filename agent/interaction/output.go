package interaction

import (
	"fmt"

	"github.com/Tangerg/scope/core/chat"
)

// Output is the final semantic Interaction result. Exactly one completion is
// present: ModelResponse when the model produced a final response without
// requesting another tool round, or DirectToolResults when every call in one
// model-requested batch targeted a DirectResultTool and returned successfully.
// ModelResponse is accumulated independently of best-effort stream Delta
// delivery, so it remains complete after delta loss or snapshot restoration.
type Output struct {
	ModelResponse *chat.Response `json:"model_response,omitzero"`

	// DirectToolResults preserves model ToolCall order.
	DirectToolResults []chat.ToolResult `json:"direct_tool_results,omitempty"`

	// ModelCalls is the number of model Effects issued by this Interaction.
	ModelCalls uint64 `json:"model_calls"`
}

func (o Output) Validate() error {
	if o.ModelCalls == 0 {
		return fmt.Errorf("%w: model_calls must be positive", ErrInvalidOutput)
	}
	if (o.ModelResponse == nil) == (len(o.DirectToolResults) == 0) {
		return fmt.Errorf("%w: requires exactly one of a model response and direct tool results", ErrInvalidOutput)
	}
	if o.ModelResponse != nil {
		return o.validateModelResponse()
	}
	return o.validateDirectToolResults()
}

func (o Output) validateModelResponse() error {
	if err := o.ModelResponse.Validate(); err != nil {
		return fmt.Errorf("%w: model response: %w", ErrInvalidOutput, err)
	}
	message := o.ModelResponse.Message
	if message == nil {
		return fmt.Errorf("%w: no finished assistant response", ErrInvalidOutput)
	}
	if message.HasToolCalls() {
		return fmt.Errorf("%w: final model response contains a pending tool call", ErrInvalidOutput)
	}
	return nil
}

func (o Output) validateDirectToolResults() error {
	seen := make(map[string]struct{}, len(o.DirectToolResults))
	for index, result := range o.DirectToolResults {
		if err := result.Validate(); err != nil {
			return fmt.Errorf("%w: direct tool result %d: %w", ErrInvalidOutput, index, err)
		}
		if result.IsError {
			return fmt.Errorf("%w: direct tool result %d failed", ErrInvalidOutput, index)
		}
		if _, duplicate := seen[result.ID]; duplicate {
			return fmt.Errorf("%w: duplicate direct tool result ID %q", ErrInvalidOutput, result.ID)
		}
		seen[result.ID] = struct{}{}
	}
	return nil
}

func (o Output) clone() Output {
	cloned := o
	cloned.ModelResponse = o.ModelResponse.Clone()
	cloned.DirectToolResults = cloneToolResults(o.DirectToolResults)
	return cloned
}

func cloneToolResults(results []chat.ToolResult) []chat.ToolResult {
	if results == nil {
		return nil
	}
	cloned := make([]chat.ToolResult, len(results))
	for index := range results {
		cloned[index] = results[index].Clone()
	}
	return cloned
}
