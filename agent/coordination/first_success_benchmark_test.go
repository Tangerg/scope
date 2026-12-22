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
			candidates, exits := race(b, size)
			slices.Reverse(exits)
			definition := firstSuccessDefinition{maxCandidates: uint32(size), accept: func(run.ChildKey, run.Termination) (bool, error) { return false, nil }}
			b.Run("exit", func(b *testing.B) {
				first, drain := turn(1), turn(2, exits[:size-1]...)
				b.ReportAllocs()
				for b.Loop() {
					execution := firstSuccessExecution{definition: &definition, state: firstSuccessState{candidates: candidates}}
					must(execution.Step(b.Context(), first))
					must(execution.Step(b.Context(), drain))
				}
			})
			b.Run("validate", func(b *testing.B) {
				calls := child.NewGroup(slices.Repeat([]child.Invocation{child.Open(run.ProcessID{})}, size)...)
				state := firstSuccessState{candidates: candidates, Calls: calls}
				point := runtest.RestorePoint(run.Payload{}, run.ExecutionState{}, turn(1).Process)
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

// race proposes size candidates and the exits that finish them, in order.
func race(b *testing.B, size int) ([]run.ChildSpec, []run.Message) {
	ref := must(CompileDeadline(conformancetest.Build, DeadlineConfig{Name: "test.candidate", Description: "Wait."})).Ref()
	argument := must(run.EncodePayload(time.Unix(0, 0).UTC()))
	candidates, exits := make([]run.ChildSpec, size), make([]run.Message, size)
	for index := range candidates {
		key := must(run.ParseChildKey(fmt.Sprintf("candidate-%d", index)))
		candidates[index] = run.ChildSpec{Key: key, Program: ref, Input: argument}
		exits[index] = run.Exit{Child: must(turn(1).Process.Child(key)), Termination: ended(index)}
	}
	return candidates, exits
}

// Include both the restored drain and the result that ends the competition.
func BenchmarkFirstSuccessRecovery(b *testing.B) {
	for _, size := range []int{2, 64, 512} {
		b.Run(fmt.Sprintf("candidates_%d", size), func(b *testing.B) {
			definition := firstSuccessDefinition{maxCandidates: uint32(size), accept: func(run.ChildKey, run.Termination) (bool, error) { return true, nil }}
			candidates, exits := race(b, size)
			execution := firstSuccessExecution{definition: &definition, state: firstSuccessState{candidates: candidates}}
			must(execution.Step(b.Context(), turn(1)))
			must(execution.Step(b.Context(), turn(2, exits[0])))
			won := must(execution.Snapshot())
			point := runtest.RestorePoint(must(run.EncodePayload(candidates)), won, turn(1).Process)
			drain := turn(3, exits[1:]...)
			b.ReportAllocs()
			for b.Loop() {
				restored := must(definition.Restore(b.Context(), point))
				if result := must(restored.Step(b.Context(), drain)); result.Kind() != run.TransitionKindComplete {
					b.Fatal("competition did not complete")
				}
			}
			b.ReportMetric(float64(won.Payload().Size()), "snapshot-B")
		})
	}
}
