package metering_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metering"
)

func Example() {
	ctx := metering.WithRecorder(context.Background(), func(receipt metering.Receipt) error {
		known, complete := receipt.Counts.Total()
		fmt.Println(receipt.Source, known, complete)
		return nil
	})
	response := &decision.Response{Metadata: &decision.ResponseMetadata{Usage: &decision.Usage{OutputTokens: new(int64(7))}}}
	if err := metering.Record(ctx, metering.DecisionCall("provider", response)); err != nil {
		panic(err)
	}
	// Output: decision 7 false
}

func TestReceiptFailurePreservesTheCallEvidence(t *testing.T) {
	storeErr := errors.New("write failed")
	providerErr := errors.New("provider failed")
	for _, kind := range []invocation.FailureKind{invocation.FailureNone, invocation.FailureUnknown, invocation.FailureFailed, invocation.FailureNotExecuted} {
		var callErr error
		if kind != invocation.FailureNone {
			callErr = &invocation.Failure{Kind: kind, Cause: providerErr}
		}
		calls := 0
		ctx := metering.WithRecorder(t.Context(), func(metering.Receipt) error {
			calls++
			return &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: storeErr}
		})
		err := metering.RecordCall(ctx, metering.Receipt{Source: metering.Embedding, ID: "one"}, callErr)
		if kind == invocation.FailureNotExecuted {
			if calls != 0 || !errors.Is(err, callErr) {
				t.Fatalf("undispatched call: recorded=%d error=%v", calls, err)
			}
			continue
		}
		want := kind
		if callErr == nil {
			want = invocation.FailureFailed
		}
		if calls != 1 || invocation.ClassifyFailure(err) != want || !errors.Is(err, storeErr) || errors.Is(err, providerErr) != (callErr != nil) {
			t.Fatalf("provider %q: recorded=%d error=%v", kind, calls, err)
		}
	}
}

func TestReceiptRetainsExplicitZeroAndDeduplicableIdentity(t *testing.T) {
	response := &chat.Response{Metadata: &chat.ResponseMetadata{ID: "real-id", Model: "test-model", Usage: &chat.Usage{}}}
	a := metering.Chat(metering.Retrieval, "binding", response)
	b := metering.Chat(metering.Retrieval, "binding", response)
	if a.ID != b.ID || a.Counts.Input != metering.Reported(0) || a.Counts.Output != metering.Reported(0) {
		t.Fatalf("invalid zero receipt %+v", a)
	}
	invalid := []metering.Receipt{{}, {ID: "known", Source: "invented"}, {ID: "known", Source: metering.Decision, Counts: metering.Counts{Reasoning: metering.Reported(1)}},
		{ID: "known", Source: metering.Decision, Counts: metering.Counts{Input: metering.Reported(-1)}}}
	for _, receipt := range invalid {
		if err := receipt.Validate(); err == nil {
			t.Fatalf("accepted invalid receipt %+v", receipt)
		}
	}
	received := 0
	ctx := metering.WithRecorder(t.Context(), func(receipt metering.Receipt) error {
		received++
		receipt.Counts.Input = metering.Reported(10)
		return nil
	})
	if err := metering.Record(ctx, a); err != nil || received != 1 || a.Counts.Input != metering.Reported(0) {
		t.Fatalf("recording mutated source: %+v %v", a, err)
	}
}
