package run_test

import (
	"encoding"
	jsonv2 "encoding/json/v2"
	"fmt"
	"testing"

	"github.com/Tangerg/scope/agent/run"
)

func TestAbsentFactsCannotBeEncodedAsDurableEvidence(t *testing.T) {
	for _, value := range []any{
		run.Payload{}, run.ExecutionState{}, run.Signal{},
		run.Effect{}, run.Settlement{}, run.Transition{}, run.Failure{},
		run.Descriptor{}, run.ProgramRef{},
		run.Termination{}, run.Batch{}, run.EffectID{},
	} {
		t.Run(fmt.Sprintf("%T", value), func(t *testing.T) {
			if encoded, err := jsonv2.Marshal(value); err == nil || len(encoded) != 0 {
				t.Fatalf("absent fact was encoded as evidence: %s, %v", encoded, err)
			}
		})
	}
	for _, record := range []run.Record{
		run.Started{}, run.Spawned{}, run.ChildCanceled{}, run.Activated{}, run.SignalAdmitted{}, run.Stepped{},
		run.EffectSettled{}, run.ExecutionFailed{}, run.Exited{}, run.ControlRequested{}, run.Checkpoint{},
	} {
		t.Run(fmt.Sprintf("%T", record), func(t *testing.T) {
			if encoded, err := jsonv2.Marshal(run.Entry{LSN: 3, Epoch: 1, Record: record}); err == nil || len(encoded) != 0 {
				t.Fatalf("absent record was encoded in an entry: %s, %v", encoded, err)
			}
			if _, encoded, err := run.EncodeRecord(record); err == nil || len(encoded) != 0 {
				t.Fatalf("absent record was encoded as evidence: %s, %v", encoded, err)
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
