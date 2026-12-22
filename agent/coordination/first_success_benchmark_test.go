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
			start := turn(1)
			calls := make([]child.Invocation, size)
			candidates := make([]run.ChildSpec, size)
			messages := make([]run.Message, size)
			exits := make([]run.Message, size-1)
			running := make([]child.Invocation, size)
			finished := ended(1)
			for index := range calls {
				key := require(run.ParseChildKey(fmt.Sprintf("candidate-%d", index)))
				candidates[index].Key = key
				id := start.EffectID(uint32(index))
				calls[index] = child.Pending()
				process := require(start.Process.Child(key))
				messages[size-1-index] = run.Completion{Effect: id, Outcome: settled(process)}
				running[index] = child.Running(process)
				if index > 0 {
					exits[size-1-index] = run.Exit{Child: process, Termination: finished}
				}
			}
			definition := firstSuccessDefinition{policy: FirstSuccess{MaxCandidates: uint32(size), Accept: func(run.ChildKey, run.Termination) (bool, error) { return false, nil }}}
			resume := turn(2, messages...)
			b.Run("admit", func(b *testing.B) {
				execution := firstSuccessExecution{definition: &definition, state: firstSuccessState{candidates: candidates, Calls: slices.Clone(calls)}}
				b.ReportAllocs()
				for b.Loop() {
					copy(execution.state.Calls, calls)
					execution.state.cursor = child.NewCursor(start)
					if _, err := execution.Step(b.Context(), resume); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("exit", func(b *testing.B) {
				execution := firstSuccessExecution{definition: &definition, state: firstSuccessState{candidates: candidates, Calls: slices.Clone(running)}}
				drain := turn(3, exits...)
				b.ReportAllocs()
				for b.Loop() {
					copy(execution.state.Calls, running)
					execution.state.cursor = child.Cursor{}
					if _, err := execution.Step(b.Context(), drain); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("validate", func(b *testing.B) {
				state := firstSuccessState{candidates: candidates, Calls: calls}
				ids := make([]run.EffectPosition, size)
				for index := range ids {
					ids[index] = start.EffectID(uint32(index)).Position()
				}
				point := runtest.RestorePoint(run.Payload{}, run.ExecutionState{}, turn(1).Process, ids...)
				b.ReportAllocs()
				for b.Loop() {
					if err := state.restore(b.Context(), definition.policy, point); err != nil {
						b.Fatal(err)
					}
				}
			})
		})
	}
}

// Include both receipt handling and the result that actually drains the
// competition. An early exit never substitutes for a cancellation receipt.
func BenchmarkFirstSuccessRecovery(b *testing.B) {
	ref := require(Compile[time.Time, time.Time](conformancetest.Compiler(b), Config{Name: "test.candidate", Description: "Wait.", Policy: Deadline{}})).ProgramRef()
	argument := require(run.EncodePayload(time.Unix(0, 0).UTC()))
	for _, size := range []int{2, 64, 512} {
		b.Run(fmt.Sprintf("candidates_%d", size), func(b *testing.B) {
			def := firstSuccessDefinition{policy: FirstSuccess{
				MaxCandidates: uint32(size), Accept: func(run.ChildKey, run.Termination) (bool, error) { return true, nil },
			}}
			calls := make([]child.Invocation, size)
			candidates := make([]run.ChildSpec, size)
			receipts := make([]run.Message, size-1)
			exits := make([]run.Message, size)
			for i := range calls {
				key := require(run.ParseChildKey(fmt.Sprintf("worker-%d", i)))
				candidates[i] = run.ChildSpec{Key: key, ProgramRef: ref, Input: argument}
				process := require(turn(1).Process.Child(key))
				calls[i] = child.Running(process)
				exits[i] = run.Exit{Child: process, Termination: ended(i)}
				if i > 0 {
					receipts[i-1] = run.Completion{Effect: turn(2).EffectID(uint32(i - 1)), Outcome: settled(struct{}{})}
				}
			}
			execution := firstSuccessExecution{definition: &def, state: firstSuccessState{candidates: candidates, Calls: calls}}
			require(execution.Step(b.Context(), turn(2, exits[0])))
			won := require(execution.Snapshot())
			ids := make([]run.EffectPosition, len(receipts))
			for index := range ids {
				ids[index] = turn(2).EffectID(uint32(index)).Position()
			}
			point := runtest.RestorePoint(require(run.EncodePayload(candidates)), won, turn(1).Process, ids...)
			cancellations, drain := turn(3, receipts...), turn(4, exits[1:]...)
			b.ReportAllocs()
			for b.Loop() {
				restored := require(def.Restore(b.Context(), point))
				require(restored.Step(b.Context(), cancellations))
				if result := require(restored.Step(b.Context(), drain)); result.Kind() != run.TransitionKindComplete {
					b.Fatal("competition did not complete")
				}
			}
			b.ReportMetric(float64(won.Payload().Size()), "snapshot-B")
		})
	}
}
