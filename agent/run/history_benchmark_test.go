package run

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func BenchmarkRuntimeHistory(b *testing.B) {
	for _, steps := range []int{16, 256} {
		b.Run(fmt.Sprintf("steps_%d", steps), func(b *testing.B) {
			store := NewMemoryStore()
			runtime := kernelRuntime(b, Config{Store: store})
			program := treeFixtureProgram(b, runtime, 0, true, false, Budget{})
			root := hostStartID().Root()
			when := time.Unix(1, 0).UTC()
			started := Started{Process: root, Program: program.Ref(), Input: must(EncodePayload(0)), Limits: DefaultTreeLimits(), At: when}
			records := []Record{started, newActivation()}
			state := must(NewExecutionState("fixture", started.Input))
			for step := uint64(1); step <= uint64(steps); step++ {
				records = append(records, Stepped{Process: root, Step: step, Transition: must(Continue()), At: when})
				if step%8 == 0 {
					capture := ProcessCheckpoint{Started: started, State: state, Progress: ProcessProgress{CommittedSteps: step}}
					records = append(records, Checkpoint{StartedProcesses: 1, Processes: []ProcessCheckpoint{capture}})
				}
			}
			if err := store.Append(b.Context(), must(NewBatch(root, 0, 0, records...))); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				history, err := runtime.History(b.Context(), root)
				if err != nil || len(history.Entries) != len(records) {
					b.Fatalf("read %d records: %v", len(history.Entries), err)
				}
			}
		})
	}
}

func BenchmarkAwaitAfterExit(b *testing.B) {
	for _, steps := range []uint64{1, 64, 512} {
		b.Run(fmt.Sprintf("steps_%d", steps), func(b *testing.B) {
			store := NewMemoryStore()
			runtime := kernelRuntime(b, Config{Store: store})
			definition := &boundaryDefinition{descriptor: kernelDescriptor(b, "test.finished"), step: func(_ context.Context, turn Turn) (Transition, error) {
				if turn.Step < steps {
					return Continue()
				}
				return Complete(must(EncodePayload(0)))
			}}
			program := must(runtime.Build().Bind[int, int](BindingConfig{Definition: definition, Revision: "one"}))
			handle := must(runtime.Start(b.Context(), program, StartRequest[int]{ID: hostStartID()}))
			must(handle.Await(b.Context()))
			finished := kernelRuntime(b, Config{Store: store}).Process(handle.ID())
			b.ReportAllocs()
			for b.Loop() {
				if result, err := finished.Await(b.Context()); err != nil || result.Termination().Status() != StatusCompleted {
					b.Fatalf("result = %v, %v", result, err)
				}
			}
		})
	}
}
