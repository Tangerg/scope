package interaction

import (
	"fmt"
	"slices"
	"testing"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func overlappingCalls(b *testing.B, count, limit int) (*definition, *chat.Response) {
	b.Helper()
	tools := concurrentToolSetTest(b, limit, scriptTool{name: "echo", classify: func(tool.Invocation) (string, bool) { return "", true }})
	calls := make([]chat.ToolCall, count)
	for index := range calls {
		calls[index] = requested("echo", fmt.Sprint(index))
	}
	return must(newDefinition(Config{Name: "test.round", Description: "Run overlapping calls.", Tools: tools})), callResponse(calls...)
}

func BenchmarkRoundValidation(b *testing.B) {
	for _, size := range []int{4, 64, 256} {
		b.Run(fmt.Sprintf("calls_%d", size), func(b *testing.B) {
			d, response := overlappingCalls(b, size, size)
			round := admittedRound(b, d, response)
			if _, err := round.start(b.Context(), testTurn(3), nil, d.tools); err != nil {
				b.Fatal(err)
			}
			positions := make([]run.EffectPosition, size)
			for index, call := range round.Calls {
				positions[index] = call.Reference
			}
			point := statePoint(run.ExecutionState{}, positions...)
			b.ReportAllocs()
			for b.Loop() {
				if err := round.validate(b.Context(), d, point); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkReversedToolCompletions(b *testing.B) {
	for _, n := range []int{4, 64, 256, 1024} {
		b.Run(fmt.Sprintf("calls_%d", n), func(b *testing.B) {
			d, response := overlappingCalls(b, n+1, n+1)
			round := admittedRound(b, d, response)
			declared, turn := testTurn(3), testTurn(4)
			if _, err := round.start(b.Context(), declared, nil, d.tools); err != nil {
				b.Fatal(err)
			}
			result := succeededCallResult(tool.NewTextOutput("ok"))
			outcome := must((toolDispatchResult{Completion: &result}).settlement())
			messages := make([]run.Message, n)
			for index := range messages {
				messages[n-1-index] = run.Completion{Effect: declared.EffectID(uint32(index)), Outcome: outcome}
			}
			turn.Inbox = must(run.NewInbox(messages...))
			started := slices.Clone(round.Calls)
			e := execution{definition: d, state: executionState{ToolRound: round}}
			b.ReportAllocs()
			for b.Loop() {
				copy(round.Calls, started)
				if _, err := e.advanceCalls(b.Context(), turn); err != nil {
					b.Fatal(err)
				}
				if round.Calls[0].Result == nil || round.Calls[n].Result != nil {
					b.Fatal("unmatched completions")
				}
			}
		})
	}
}

func BenchmarkPendingCallCheckpoint(b *testing.B) {
	for _, size := range []int{4, 64, 256} {
		b.Run(fmt.Sprintf("calls_%d", size), func(b *testing.B) {
			d, response := overlappingCalls(b, size, size)
			positions := make([]run.EffectPosition, size)
			for index := range positions {
				positions[index] = testTurn(2).EffectID(uint32(index)).Position()
			}
			current := must(d.Start(testPayload()))
			advance(b, current, 1)
			advance(b, current, 2, run.Completion{Effect: testTurn(1).EffectID(0), Outcome: must((resultEnvelope{ModelResult: response}).settlement())})
			point := statePoint(must(current.Snapshot()), positions...)
			b.ReportAllocs()
			for b.Loop() {
				point.State = must(current.Snapshot())
				current = must(d.Restore(b.Context(), point))
			}
			b.ReportMetric(float64(len(point.State.Payload().JSON())), "wire-B")
		})
	}
}
