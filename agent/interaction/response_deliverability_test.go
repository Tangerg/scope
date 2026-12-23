package interaction

import (
	"strings"
	"testing"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

func TestCompleteFailsDefinitelyWhenFinalOutputExceedsDeliverableSize(t *testing.T) {
	definition, err := newDefinition(Config{
		Name: "interaction.oversize", Description: "Check the deliverable output bound.",
	})
	if err != nil {
		t.Fatal(err)
	}
	execution := &execution{definition: definition, state: executionState{
		WorkingContext:    workingContext{Input: testInput()},
		executionProgress: executionProgress{ModelCallCount: 1},
	}}

	message := chat.NewAssistantMessage(chat.NewTextPart(strings.Repeat("x", run.MaxPayloadBytes)))
	output := Output{
		ModelResponse: &chat.Response{Message: &message, FinishReason: chat.FinishReasonStop},
		ModelCalls:    1,
	}
	if validateErr := output.Validate(); validateErr != nil {
		t.Fatalf("test output is not structurally valid: %v", validateErr)
	}

	transition, completeErr := execution.complete(testTurn(2), output)
	if completeErr != nil {
		t.Fatalf("undeliverable output returned an opaque error, not a definite failure: %v", completeErr)
	}
	failure, failed := transition.Failure()
	if !failed || failure.Classification() != FailureOutputTooLarge {
		t.Fatalf("transition = %+v, want a definite interaction.limit.response_bytes failure", transition)
	}
}
