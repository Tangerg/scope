package metering_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/core/metering"
)

func Example() {
	ctx := metering.WithRecorder(context.Background(), func(receipt metering.Receipt) error {
		fmt.Println(receipt.Source, receipt.Tokens.OutputTokens, receipt.InputUnknown)
		return nil
	})
	response := &decision.Response{Metadata: &decision.ResponseMetadata{Usage: &decision.Usage{OutputTokens: new(int64(7))}}}
	if err := metering.Record(ctx, metering.DecisionCall("provider", response)); err != nil {
		panic(err)
	}
	// Output: decision 7 true
}

func TestReceiptRetainsExplicitZeroAndDeduplicableIdentity(t *testing.T) {
	response := &chat.Response{Metadata: &chat.ResponseMetadata{ID: "real-id", Model: "test-model", Usage: &chat.Usage{}}}
	a := metering.Chat(metering.Retrieval, "binding", response)
	b := metering.Chat(metering.Retrieval, "binding", response)
	if a.ID != b.ID || a.Tokens == nil || a.Tokens == response.Metadata.Usage || a.InputUnknown || a.OutputUnknown {
		t.Fatalf("invalid zero receipt %+v", a)
	}
	invalid := []metering.Receipt{{}, {ID: "known", Source: "invented"}, {ID: "known", Source: metering.Decision, OutputUnknown: true},
		{ID: "known", Source: metering.Decision, Tokens: &chat.Usage{InputTokens: 1}, InputUnknown: true}}
	for _, receipt := range invalid {
		if err := receipt.Validate(); err == nil {
			t.Fatalf("accepted invalid receipt %+v", receipt)
		}
	}
	received := 0
	ctx := metering.WithRecorder(t.Context(), func(receipt metering.Receipt) error {
		received++
		receipt.Tokens.InputTokens = 10
		return nil
	})
	if err := metering.Record(ctx, a); err != nil || received != 1 || a.Tokens.InputTokens != 0 {
		t.Fatalf("recording mutated source: %+v %v", a, err)
	}
}
