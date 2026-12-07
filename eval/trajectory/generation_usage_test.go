package trajectory

import (
	"errors"
	"testing"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/metering"
)

func TestReconciledUsageKeepsObservedCountsAndRejectsReceiptCollisions(t *testing.T) {
	effect := run.EffectID{Process: (run.StartID{Scope: "test", Key: "usage"}).Root(), Step: 1}
	projection := callProjection{usage: make(map[string]UsageEntry)}
	observed := interaction.ModelSettlement{Outcome: interaction.ModelOutcomeUnknown, Response: &chat.Response{Metadata: &chat.ResponseMetadata{Usage: &chat.Usage{InputTokens: 7}}}}
	if err := projection.recordGeneration(effect, observed); err != nil {
		t.Fatal(err)
	}
	final := interaction.ModelSettlement{Outcome: interaction.ModelOutcomeSucceeded}
	if err := projection.recordGeneration(effect, final); err != nil {
		t.Fatal(err)
	}
	id := generationUsage(effect, nil).Receipt.ID
	if got := projection.usage[id].Receipt.Tokens; got == nil || got.InputTokens != 7 {
		t.Fatalf("lost partial receipt: %v", got)
	}
	projection.usage[id] = UsageEntry{Receipt: metering.Receipt{ID: id, Source: metering.Summary}}
	if err := projection.recordGeneration(effect, final); !errors.Is(err, ErrInvalidTrajectory) {
		t.Fatalf("receipt collision accepted: %v", err)
	}
}
