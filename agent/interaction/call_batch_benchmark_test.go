package interaction

import (
	"fmt"
	"testing"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func BenchmarkCallBatchAdmission(b *testing.B) {
	for _, size := range []int{4, 64, 256} {
		b.Run(fmt.Sprintf("calls_%d", size), func(b *testing.B) {
			tools := concurrentToolSetTest(b, size, scriptTool{name: "echo", classify: func(tool.Invocation) (string, bool) { return "", true }})
			current := mustValue(newDefinition(Config{Name: "test.batch", Description: "Admit a pending batch.", Tools: tools}))
			calls := make([]chat.ToolCall, size)
			batch := callBatch{Invocations: make([]callInvocation, size)}
			turn := testTurn(3)
			ids := make([]run.EffectPosition, size)
			for index := range batch.Invocations {
				ids[index] = turn.EffectID(uint32(index)).Position()
				calls[index] = requested("echo", fmt.Sprint(index))
				batch.Invocations[index] = callInvocation{reference: ids[index]}
			}
			batch.window = admittedCalls(b, current.tools, calls...)
			point := runtest.RestorePoint(run.ExecutionState{}, turn.Process, ids...)
			b.ReportAllocs()
			for b.Loop() {
				if err := batch.validate(b.Context(), current, point); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkReversedToolCompletions(b *testing.B) {
	for _, n := range []int{4, 64, 256, 1024} {
		b.Run(fmt.Sprintf("calls_%d", n), func(b *testing.B) {
			// One call never settles, so each iteration measures matching alone.
			tools := concurrentToolSetTest(b, n+1, scriptTool{name: "echo", classify: func(tool.Invocation) (string, bool) { return "", true }})
			d := mustValue(newDefinition(Config{Name: "test.completions", Description: "Consume a reversed batch.", Tools: tools}))
			calls := make([]chat.ToolCall, n+1)
			messages := make([]run.Message, n)
			round := &toolCallRound{Batch: callBatch{Invocations: make([]callInvocation, n+1)}}
			declared := testTurn(3)
			turn := testTurn(4)
			result := succeededCallResult(tool.NewTextOutput("ok"))
			outcome := mustValue((toolDispatchResult{Completion: &result}).settlement())
			initial := make([]callInvocation, n+1)
			for index := range calls {
				id := declared.EffectID(uint32(index))
				calls[index] = requested("echo", fmt.Sprint(index))
				initial[index] = callInvocation{reference: id.Position()}
				if index < n {
					messages[n-1-index] = run.Completion{Effect: id, Outcome: outcome}
				}
			}
			round.Batch.window = admittedCalls(b, d.tools, calls...)
			turn.Messages = mustValue(run.NewInbox(messages...))
			e := execution{definition: d, state: executionState{ToolRound: round}}
			b.ReportAllocs()
			for b.Loop() {
				copy(round.Batch.Invocations, initial)
				if _, err := e.advanceCalls(b.Context(), turn); err != nil {
					b.Fatal(err)
				}
				if active, _, err := round.Batch.obligations(); err != nil || active != 1 {
					b.Fatal("unmatched completions", active, err)
				}
			}
		})
	}
}

func BenchmarkPendingCallCheckpoint(b *testing.B) {
	for _, size := range []int{4, 64, 256} {
		b.Run(fmt.Sprintf("calls_%d", size), func(b *testing.B) {
			tools := concurrentToolSetTest(b, size, scriptTool{name: "echo", classify: func(tool.Invocation) (string, bool) { return "", true }})
			d := mustValue(newDefinition(Config{Name: "test.checkpoint", Description: "Checkpoint a dispatched window.", Tools: tools}))
			calls := make([]chat.ToolCall, size)
			ids := make([]run.EffectPosition, size)
			for i := range calls {
				calls[i] = requested("echo", fmt.Sprint(i))
				ids[i] = testTurn(2).EffectID(uint32(i)).Position()
			}
			current := mustValue(d.Start(mustValue(run.EncodePayload(testInput()))))
			advance(b, current, 1)
			advance(b, current, 2, run.Completion{Effect: testTurn(1).EffectID(0), Outcome: mustValue((resultEnvelope{ModelResult: callResponse(calls...)}).settlement())})
			point := runtest.RestorePoint(mustValue(current.Snapshot()), testTurn(1).Process, ids...)
			b.ReportAllocs()
			for b.Loop() {
				point.State = mustValue(current.Snapshot())
				current = mustValue(d.Restore(b.Context(), point))
			}
			b.ReportMetric(float64(len(point.State.Payload().JSON())), "wire-B")
		})
	}
}
