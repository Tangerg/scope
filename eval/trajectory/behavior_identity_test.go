package trajectory

import (
	"bytes"
	jsonv2 "encoding/json/v2"
	"testing"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

func TestBehaviorProjectionPreservesContinuationBindingWithoutRootIdentity(t *testing.T) {
	encode := func(root string, original run.EffectPosition) []byte {
		t.Helper()
		process := run.StartID{Scope: "test", Key: root}.Root()
		intent := interaction.ToolCallIntent{Call: chat.ToolCall{ID: "provider-call", Name: "weather", Arguments: `{}`}}
		if original.Valid() {
			intent.ContinuationOf = original.ID(process)
		}
		encoded, err := jsonv2.Marshal(behaviorToolOf(interaction.ToolCall{
			EffectID: run.EffectID{Process: process, Step: 5}, ToolCallIntent: intent,
			Settlement: &interaction.ToolSettlement{Outcome: interaction.ToolOutcomeSucceeded},
		}, rootProcessPath))
		if err != nil {
			t.Fatal(err)
		}
		return encoded
	}
	original := run.EffectPosition{Step: 2, Index: 1}
	continued := encode("first", original)
	if bytes.Equal(continued, encode("first", run.EffectPosition{})) {
		t.Fatal("an independent call and a continuation acquired the same semantic behavior")
	}
	if !bytes.Equal(continued, encode("second", original)) {
		t.Fatal("the runtime root changed the behavior of the same continuation")
	}
}
