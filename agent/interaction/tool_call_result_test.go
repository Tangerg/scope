package interaction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/tool"
)

func completedDispatch(result toolCallResult) toolDispatchResult {
	return toolDispatchResult{Completion: &result}
}

// A tool error settles the call only through a valid tool.Failure; any other
// cause, including a joined independent error, leaves the outcome unknown.
// A Failure's own cause is a diagnostic and never changes its disposition.
func TestSettleToolCallPolicy(t *testing.T) {
	structured := mustValue(tool.NewJSONOutput(json.RawMessage(`{"value":42}`)))
	refused := tool.NewTextOutput("current call refused")
	invalidOutput := tool.Output{Details: json.RawMessage(`{`)}
	failure := func(kind tool.FailureKind, output tool.Output, cause error) *tool.Failure {
		return mustValue(tool.NewFailure(tool.FailureConfig{Kind: kind, Output: output, Cause: cause}))
	}
	unknown := errors.New(strings.Repeat("x", 3_000))
	joined := errors.Join(failure(tool.FailureKindRejected, refused, nil), unknown)
	nilFailure := fmt.Errorf("invalid: %w", (*tool.Failure)(nil))
	zeroFailure := fmt.Errorf("invalid: %w", &tool.Failure{})
	for _, test := range []struct {
		name   string
		result tool.Result
		err    error
		want   toolDispatchResult
		causes []error
	}{
		{name: "structured success", result: tool.Result{Output: structured}, want: completedDispatch(succeededCallResult(structured))},
		{name: "empty success", want: completedDispatch(toolCallResult{Disposition: ResultSucceeded})},
		{name: "invalid output", result: tool.Result{Output: invalidOutput}, causes: []error{tool.ErrInvalidOutput}},
		{name: "unknown cause", result: tool.Result{Output: refused}, err: unknown, causes: []error{unknown}},
		{name: "canceled", result: tool.Result{Output: invalidOutput}, err: context.Canceled, causes: []error{context.Canceled}},
		{name: "deadline", result: tool.Result{Output: invalidOutput}, err: context.DeadlineExceeded, causes: []error{context.DeadlineExceeded}},
		{name: "nil failure", err: nilFailure, causes: []error{nilFailure}},
		{name: "zero failure", err: zeroFailure, causes: []error{zeroFailure}},
		{name: "joined failure", err: joined, causes: []error{unknown}},
		{name: "failed", err: fmt.Errorf("wrapped: %w", failure(tool.FailureKindFailed, structured, errors.New("partial"))), want: completedDispatch(failedCallResult(structured))},
		{name: "failed after cancellation", result: tool.Result{Output: structured}, err: errors.Join(nil, failure(tool.FailureKindFailed, structured, context.Canceled)), want: completedDispatch(failedCallResult(structured))},
		{name: "failed after deadline", err: fmt.Errorf("host: %w", failure(tool.FailureKindFailed, structured, context.DeadlineExceeded)), want: completedDispatch(failedCallResult(structured))},
		{name: "rejected", result: tool.Result{Output: structured}, err: fmt.Errorf("wrapped: %w", failure(tool.FailureKindRejected, refused, errors.New("private authorization detail"))), want: completedDispatch(toolCallResult{Disposition: ResultRejected, Output: refused})},
		{name: "rejected after cancellation", err: fmt.Errorf("current call: %w", failure(tool.FailureKindRejected, refused, context.Canceled)), want: completedDispatch(toolCallResult{Disposition: ResultRejected, Output: refused})},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := settleToolCall(test.result, test.err)
			if !reflect.DeepEqual(result, test.want) || (err == nil) != (len(test.causes) == 0) {
				t.Fatalf("result=%+v error=%v", result, err)
			}
			for _, cause := range test.causes {
				if !errors.Is(err, cause) {
					t.Fatalf("error %v lost cause %v", err, cause)
				}
			}
		})
	}

	success := mustValue(settleToolCall(tool.Result{Output: structured}, nil))
	structured.Details[0] = '['
	if string(success.Completion.Output.Details) != `{"value":42}` {
		t.Fatal("model feedback retained caller-owned output")
	}
}
