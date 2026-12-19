package coordination

import (
	"fmt"
	"slices"
	"testing"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
)

func BenchmarkFirstSuccessBatch(b *testing.B) {
	for _, size := range []int{4, 64, 512} {
		b.Run(fmt.Sprintf("candidates_%d", size), func(b *testing.B) {
			start := turn(1)
			calls := make([]candidateCall, size)
			messages := make([]run.Message, size)
			exits := make([]run.Message, size-1)
			running := make([]candidateCall, size)
			finished := ended(1)
			for index := range calls {
				key := require(run.ParseChildKey(fmt.Sprintf("candidate-%d", index)))
				id := start.EffectID(uint32(index))
				calls[index] = candidateCall{Key: key, Invocation: child.Invocation{Request: &id}}
				process := require(start.Process.Child(key))
				messages[size-1-index] = run.Completion{Effect: id, Outcome: settled(process)}
				running[index] = candidateCall{Key: key, Invocation: child.Invocation{Process: &process}}
				if index > 0 {
					exits[size-1-index] = run.Exit{Child: process, Termination: finished}
				}
			}
			definition := firstSuccessDefinition{policy: FirstSuccess{MaxCandidates: uint32(size), Accept: func(run.ChildKey, run.Termination) (bool, error) { return false, nil }}}
			resume := turn(2, messages...)
			b.Run("admit", func(b *testing.B) {
				execution := firstSuccessExecution{definition: &definition, state: firstSuccessState{Calls: slices.Clone(calls)}}
				b.ReportAllocs()
				for b.Loop() {
					copy(execution.state.Calls, calls)
					if _, err := execution.Step(b.Context(), resume); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("exit", func(b *testing.B) {
				execution := firstSuccessExecution{definition: &definition, state: firstSuccessState{Calls: slices.Clone(running)}}
				drain := turn(3, exits...)
				b.ReportAllocs()
				for b.Loop() {
					copy(execution.state.Calls, running)
					if _, err := execution.Step(b.Context(), drain); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("validate", func(b *testing.B) {
				state := firstSuccessState{Calls: calls}
				b.ReportAllocs()
				for b.Loop() {
					if err := state.validate(b.Context(), definition.policy); err != nil {
						b.Fatal(err)
					}
				}
			})
		})
	}
}
