package trajectory

import (
	"errors"
	"strings"
	"testing"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/metering"
)

func TestReconciledUsageKeepsObservedCountsAndModel(t *testing.T) {
	root, err := run.ParseProcessID("root/" + strings.Repeat("a", 256) + "/" + strings.Repeat("b", 256))
	if err != nil {
		t.Fatal(err)
	}
	for _, usage := range []*chat.Usage{nil, {InputTokens: 7}} {
		ledger := make(usageLedger)
		call := ModelCall{EffectID: run.EffectID{Process: root, Step: 1}}
		observed := interaction.ModelSettlement{
			Outcome:  interaction.ModelOutcomeUnknown,
			Response: &chat.Response{Metadata: &chat.ResponseMetadata{Model: "reported", Usage: usage}},
		}
		if err := ledger.recordGeneration(call, observed); err != nil {
			t.Fatal(err)
		}
		call.Settlement = &observed
		final := interaction.ModelSettlement{Outcome: interaction.ModelOutcomeFailed, Diagnostic: "rejected"}
		if err := ledger.recordGeneration(call, final); err != nil {
			t.Fatal(err)
		}
		got := ledger.entries(processPaths{root: rootProcessPath})
		if len(got) != 1 || got[0].EffectID != call.EffectID {
			t.Fatalf("expected one logical call: %+v", got)
		}
		r := got[0].Receipt
		if err := r.Validate(); err != nil || r.Model != "reported" {
			t.Fatalf("invalid receipt %+v: %v", r, err)
		}
		known, complete := r.Counts.Total()
		if usage != nil && (known != 7 || !complete) || usage == nil && (known != 0 || complete) {
			t.Fatalf("usage changed: %+v", r)
		}
	}
}

func TestAuxiliaryReceiptCannotClaimGeneration(t *testing.T) {
	effect := run.EffectID{Process: (run.StartID{Scope: "test", Key: "usage"}).Root(), Step: 1}
	call := ModelCall{EffectID: effect}
	for _, source := range []metering.Source{metering.Summary, metering.Generation} {
		ledger := make(usageLedger)
		receipt := metering.Receipt{
			ID:     metering.GenerationReceipt(effect.String(), nil).ID,
			Source: source,
			Counts: metering.Counts{Input: metering.Reported(19)},
		}
		if err := ledger.recordReceipts(effect, []metering.Receipt{receipt}); err != nil {
			t.Fatal(err)
		}
		final := interaction.ModelSettlement{Outcome: interaction.ModelOutcomeSucceeded, Response: &chat.Response{Metadata: &chat.ResponseMetadata{Usage: &chat.Usage{InputTokens: 3}}}}
		if err := ledger.recordGeneration(call, final); !errors.Is(err, ErrInvalidTrajectory) {
			t.Fatalf("receipt collision accepted: %v", err)
		}
		if got := ledger[receipt.ID].Receipt; got != receipt {
			t.Fatalf("receipt overwritten: %+v", got)
		}
	}
}
