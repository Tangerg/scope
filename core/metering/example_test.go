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
	ctx := metering.NewRecorder(func(receipt metering.Receipt) error {
		known, complete := receipt.Counts.Total()
		fmt.Println(receipt.Source, known, complete)
		return nil
	}).WithContext(context.Background())
	response := &decision.Response{Metadata: &decision.ResponseMetadata{Usage: &decision.Usage{OutputTokens: new(int64(7))}}}
	if err := metering.FromContext(ctx).RecordDecision("provider", response, nil); err != nil {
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
		recorder := metering.NewRecorder(func(metering.Receipt) error {
			calls++
			return &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: storeErr}
		})
		err := recorder.RecordEmbedding(nil, callErr)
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
	recorder := metering.NewRecorder(func(receipt metering.Receipt) error {
		received++
		receipt.Counts.Input = metering.Reported(10)
		return nil
	})
	if err := recorder.Record(a); err != nil || received != 1 || a.Counts.Input != metering.Reported(0) {
		t.Fatalf("recording mutated source: %+v %v", a, err)
	}
}

func TestRecorderReconcilesResponseEvidenceEvenWithoutASink(t *testing.T) {
	declined := &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: errors.New("declined")}
	failed := errors.New("sink unavailable")
	var recorded []metering.Receipt
	recorder := metering.NewRecorder(func(receipt metering.Receipt) error {
		recorded = append(recorded, receipt)
		return failed
	})
	for _, r := range []metering.Recorder{{}, recorder} {
		err := r.RecordDecision("", &decision.Response{Metadata: &decision.ResponseMetadata{Usage: &decision.Usage{OutputTokens: new(int64(0))}}}, declined)
		if !errors.Is(err, declined) || invocation.ClassifyFailure(err) != invocation.FailureUnknown {
			t.Fatalf("provider evidence changed: %v", err)
		}
		if errors.Is(err, failed) != (len(recorded) != 0) {
			t.Fatalf("sink error: %v", err)
		}
	}
	if len(recorded) != 1 || recorded[0].Counts != (metering.Counts{Output: metering.Reported(0)}) {
		t.Fatalf("lost partial report: %+v", recorded)
	}
}
