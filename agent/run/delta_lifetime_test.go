package run

import (
	"context"
	"runtime"
	"testing"
	"weak"
)

func TestReapedUnknownKeepsEvidenceWithoutDeltaStream(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	rt := kernelRuntime(t, Config{Deltas: make(chan Delta, 1)})
	child := lifecycleCallProgram(t, rt, replaySameIdentity, DispatcherFunc(func(_ context.Context, _ EffectRequest, emit DeltaEmitter) (Settlement, error) {
		emit(nullPayload)
		return NewSettlement(SettlementStatusUnknown, nullPayload)
	}))
	parent := treeFixtureParent(t, rt, true, Budget{}, child.Erase())
	handle := controlValue(rt.Start(ctx, parent, StartRequest[int]{ID: hostStartID()}))
	id := lifecycleUnknown(t, ctx, handle)
	tree := handle.writer
	tree.mu.RLock()
	stream := weak.Make(tree.state.lookup(id.Process).pending[id.Position()].dispatch.stream)
	tree.mu.RUnlock()
	if stream.Value() == nil {
		t.Fatal("missing stream before replay")
	}
	ch, ok := rt.Process(id.Process)
	if !ok {
		t.Fatal("missing child")
	}
	if err := ch.Kill(ctx, "stop"); err != nil {
		t.Fatal(err)
	}
	for entry, err := range rt.Follow(ctx, handle.ID(), 0) {
		if err != nil {
			t.Fatal(err)
		}
		if step, ok := entry.Record.(Stepped); ok && step.Process == handle.ID() && len(step.Transition.Waits()) != 0 {
			break
		}
	}
	root := controlValue(rt.Inspect(ctx, handle.ID())).Processes[0]
	if len(root.ReapedEffects) != 1 || root.ReapedEffects[0].Request.ID() != id {
		t.Fatal("lost unknown outcome")
	}
	runtime.GC()
	runtime.GC()
	if stream.Value() != nil {
		t.Fatal("live parent retained its reaped child's delta stream")
	}
	runtime.KeepAlive(handle)
}
