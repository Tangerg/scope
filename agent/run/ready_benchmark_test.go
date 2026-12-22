package run

import (
	"strconv"
	"testing"
)

// Each child wakes twice. A due checkpoint can release terminal siblings
// before it lets any other process start a Step.
func BenchmarkReadySiblings(b *testing.B) {
	for _, sample := range []struct {
		width   int
		barrier bool
	}{{1, false}, {16, false}, {512, false}, {4096, false}, {16, true}, {512, true}, {4096, true}} {
		width := sample.width
		name := "normal/"
		if sample.barrier {
			name = "checkpoint/"
		}
		b.Run(name+strconv.Itoa(width), func(b *testing.B) {
			runtime := kernelRuntime(b, Config{})
			root := controlValue(ParseProcessID("ready"))
			parent := newProcessState(Started{Process: root})
			tree := newTreeWriter(b.Context(), runtime, &treeState{root: root, rootProcess: parent})
			b.Cleanup(tree.cancel)
			children := make([]*processState, width)
			for i := range children {
				key := controlValue(ParseChildKey(strconv.Itoa(i)))
				child := newProcessState(Started{Process: controlValue(root.Child(key))})
				if sample.barrier && i%2 != 0 {
					child.terminal = Termination{cause: TerminationCauseHostCancellation, reason: "stop"}
				}
				parent.retain(key, child)
				children[i] = child
			}
			b.ReportAllocs()
			for b.Loop() {
				for _, child := range children {
					tree.enqueue(child)
					tree.enqueue(child)
				}
				if sample.barrier {
					tree.checkpointAfter = runtime.checkpointInterval
					for i := 1; i < len(children); i += 2 {
						if tree.dequeue() != children[i] {
							b.Fatal("wrong terminal child")
						}
					}
					if tree.dequeue() != nil {
						b.Fatal("barrier lost")
					}
					tree.checkpointAfter = 0
				}
				for _, child := range children {
					if child.terminal.Valid() {
						continue
					}
					if tree.dequeue() != child {
						b.Fatal("wrong child")
					}
				}
				if tree.dequeue() != nil {
					b.Fatal("scheduled twice")
				}
			}
		})
	}
}

// Include durable dispatch, completion and joining the children in a fresh tree.
func BenchmarkReadyTree(b *testing.B) {
	for _, width := range []int{1, 16, 128} {
		b.Run(strconv.Itoa(width), func(b *testing.B) {
			build := kernelRuntime(b, Config{})
			program := treeFixtureProgram(b, build, width, false, false, Budget{})
			b.ReportAllocs()
			for b.Loop() {
				rt := controlValue(New(b.Context(), Config{
					Build: kernelTestBuild, Store: NewMemoryStore(), TreeLimits: TreeLimits{MaxActiveChildren: uint32(width)},
				}))
				h := controlValue(rt.Start(b.Context(), program, StartRequest[int]{ID: hostStartID()}))
				result := controlValue(h.Await(b.Context()))
				if got := controlValue(result.Output()); got != width {
					b.Fatalf("output = %d, want %d", got, width)
				}
				if err := rt.Close(b.Context()); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
