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
			root := must(ParseProcessID("root"))
			parent := newProcessState(Started{Process: root})
			writer := newTreeWriter(b.Context(), runtime, &treeState{root: root, rootProcess: parent})
			b.Cleanup(writer.cancel)
			key := must(ParseChildKey("finished"))
			child := newProcessState(Started{Process: must(root.Child(key))})
			parent.retain(key, child)
			child.terminate(Termination{output: must(EncodePayload(42))})
			call := must(NewDispatcherEffect(nullPayload, replayNever))
			for i := range count {
				id := EffectID{Process: root, Step: 1, Index: uint32(i)}
				parent.prepare(id.Position(), call, Settlement{}, count)
				writer.jobs[id] = &dispatchJob{}
			}
			b.ReportAllocs()
			for b.Loop() {
				if !writer.readyToExit(child) {
					b.Fatal("unrelated work blocked exit")
				}
			}
		})
	}
}
