package coordination

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
)

func BenchmarkFirstSuccessBatch(b *testing.B) {
	for _, size := range []int{4, 64, 512} {
		b.Run(fmt.Sprintf("candidates_%d", size), func(b *testing.B) {
			parent := turn(1).Process
			racing := make(child.Group, size)
			candidates := make([]run.ChildSpec, size)
			exits := make([]run.Message, size-1)
			finished := ended(1)
			for index := range racing {
				key := require(run.ParseChildKey(fmt.Sprintf("candidate-%d", index)))
				candidates[index].Key = key
				process := require(parent.Child(key))
				racing[index] = child.Open(process)
				if index > 0 {
					exits[size-1-index] = run.Exit{Child: process, Termination: finished}
				}
			}
			definition := firstSuccessDefinition{maxCandidates: uint32(size), accept: func(run.ChildKey, run.Termination) (bool, error) { return false, nil }}
			b.Run("exit", func(b *testing.B) {
				execution := firstSuccessExecution{definition: &definition, state: firstSuccessState{candidates: candidates, Calls: slices.Clone(racing)}}
				drain := turn(3, exits...)
				b.ReportAllocs()
				for b.Loop() {
					copy(execution.state.Calls, racing)
					if _, err := execution.Step(b.Context(), drain); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("validate", func(b *testing.B) {
				state := firstSuccessState{candidates: candidates, Calls: racing}
				point := runtest.RestorePoint(run.Payload{}, run.ExecutionState{}, parent)
				b.ReportAllocs()
				for b.Loop() {
					if err := state.restore(b.Context(), definition.accept, point); err != nil {
						b.Fatal(err)
					}
				}
			})
		})
	}
}

// Include both the restored drain and the result that ends the competition.
func BenchmarkFirstSuccessRecovery(b *testing.B) {
	ref := require(CompileDeadline(conformancetest.Compiler(b), DeadlineConfig{Name: "test.candidate", Description: "Wait."})).ProgramRef()
	argument := require(run.EncodePayload(time.Unix(0, 0).UTC()))
	for _, size := range []int{2, 64, 512} {
		b.Run(fmt.Sprintf("candidates_%d", size), func(b *testing.B) {
			def := firstSuccessDefinition{maxCandidates: uint32(size), accept: func(run.ChildKey, run.Termination) (bool, error) { return true, nil }}
			calls := make(child.Group, size)
			candidates := make([]run.ChildSpec, size)
			exits := make([]run.Message, size)
			for i := range calls {
				key := require(run.ParseChildKey(fmt.Sprintf("worker-%d", i)))
				candidates[i] = run.ChildSpec{Key: key, ProgramRef: ref, Input: argument}
				process := require(turn(1).Process.Child(key))
				calls[i] = child.Open(process)
				exits[i] = run.Exit{Child: process, Termination: ended(i)}
			}
			execution := firstSuccessExecution{definition: &def, state: firstSuccessState{candidates: candidates, Calls: calls}}
			require(execution.Step(b.Context(), turn(2, exits[0])))
			won := require(execution.Snapshot())
			point := runtest.RestorePoint(require(run.EncodePayload(candidates)), won, turn(1).Process)
			drain := turn(3, exits[1:]...)
			b.ReportAllocs()
			for b.Loop() {
				restored := require(def.Restore(b.Context(), point))
				if result := require(restored.Step(b.Context(), drain)); result.Kind() != run.TransitionKindComplete {
					b.Fatal("competition did not complete")
				}
			}
			b.ReportMetric(float64(won.Payload().Size()), "snapshot-B")
		})
	}
}
