package run_test

import (
	"encoding"
	"fmt"
	"testing"

	"github.com/Tangerg/scope/agent/run"
)

func TestAbsentFactsCannotBeEncodedAsDurableEvidence(t *testing.T) {
	for _, value := range []interface{ MarshalJSON() ([]byte, error) }{
		run.Payload{}, run.ExecutionState{},
		run.Effect{}, run.Settlement{}, run.Transition{}, run.Failure{},
		run.Descriptor{}, run.ProgramRef{},
		run.Termination{}, run.Batch{}, run.EffectID{},
	} {
		t.Run(fmt.Sprintf("%T", value), func(t *testing.T) {
			if encoded, err := value.MarshalJSON(); err == nil || len(encoded) != 0 {
				t.Fatalf("absent fact was encoded as evidence: %s, %v", encoded, err)
			}
		})
	}
	for _, value := range []encoding.TextMarshaler{
		run.ProcessID{}, run.SignalID{}, run.WaitKey{}, run.ChildKey{}, run.Digest{}, run.Capability{},
	} {
		t.Run(fmt.Sprintf("%T", value), func(t *testing.T) {
			if encoded, err := value.MarshalText(); err == nil || len(encoded) != 0 {
				t.Fatalf("absent identity was encoded: %q, %v", encoded, err)
			}
		})
	}
}
