package run

import (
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
			started := Started{Process: root, Program: program.ProgramRef(), Input: controlValue(EncodePayload(0)), Limits: DefaultTreeLimits(), At: when}
			records := []Record{started, Activated{}}
			state := controlValue(NewExecutionState("fixture", started.Input))
			for step := uint64(1); step <= uint64(steps); step++ {
				records = append(records, Stepped{Process: root, Step: step, Transition: controlValue(Continue(0)), At: when})
				if step%8 == 0 {
					capture := ProcessCheckpoint{Started: started, State: state, Progress: ProcessProgress{CommittedSteps: step}}
					records = append(records, Checkpoint{Processes: []ProcessCheckpoint{capture}})
				}
			}
			if err := store.Append(b.Context(), controlValue(NewBatch(root, 0, 0, records...))); err != nil {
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
