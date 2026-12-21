package conformancetest

import (
	"testing"

	"github.com/Tangerg/scope/agent/run"
)

// FuzzRestoreRoundTrip requires every state Restore admits to survive its own
// Snapshot. A member absent from a record never reaches its type's decoder, so
// an admitted state that snapshots into one Restore refuses exposes a check the
// Strategy left to a decoder that never ran.
func FuzzRestoreRoundTrip(f *testing.F, definition run.Definition, kind string, seeds ...run.RestorePoint) {
	f.Helper()
	for index, seed := range seeds {
		f.Add(uint64(index), []byte(seed.State.Payload().JSON()))
	}
	f.Fuzz(func(t *testing.T, index uint64, data []byte) {
		payload, err := run.ParsePayload(data)
		if err != nil {
			return
		}
		state, err := run.NewExecutionState(kind, payload)
		if err != nil {
			return
		}
		point := seeds[index%uint64(len(seeds))]
		point.State = state
		execution, err := definition.Restore(t.Context(), point)
		if err != nil {
			return
		}
		first, err := execution.Snapshot()
		if err != nil {
			t.Fatalf("admitted state cannot snapshot: %v", err)
		}
		point.State = first
		restored, err := definition.Restore(t.Context(), point)
		if err != nil {
			t.Fatalf("admitted state does not restore from its own snapshot: %v\nrecord: %s", err, data)
		}
		second, err := restored.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		if !first.Payload().Equal(second.Payload()) {
			t.Fatalf("snapshot changed across Restore\nfirst: %s\nsecond: %s", first.Payload().JSON(), second.Payload().JSON())
		}
	})
}
