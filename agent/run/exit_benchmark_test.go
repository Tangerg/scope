package run

import (
	"strconv"
	"testing"
)

// A completed child must not scan the calls still running in its parent.
func BenchmarkExitReadiness(b *testing.B) {
	for _, count := range []int{0, 16, 512, 4096} {
		b.Run(strconv.Itoa(count), func(b *testing.B) {
			runtime := kernelRuntime(b, Config{})
			root := controlValue(ParseProcessID("root"))
			parent := newProcessState(Started{Process: root})
			tree := newTreeRuntime(b.Context(), runtime, &treeState{root: root, rootProcess: parent})
			b.Cleanup(tree.cancel)
			key := controlValue(ParseChildKey("finished"))
			child := newProcessState(Started{Process: controlValue(root.Child(key))})
			parent.retain(key, child)
			child.terminate(Termination{output: controlValue(EncodePayload(42))})
			call := controlValue(NewDispatcherEffect(nullPayload, replayNever))
			for i := range count {
				id := EffectID{Process: root, Step: 1, Index: uint32(i)}
				parent.prepare(EffectIntent{ID: id, Effect: call}, Settlement{}, count)
				tree.jobs[id] = &dispatchJob{}
			}
			b.ReportAllocs()
			for b.Loop() {
				if !tree.readyToExit(child) {
					b.Fatal("unrelated work blocked exit")
				}
			}
		})
	}
}
