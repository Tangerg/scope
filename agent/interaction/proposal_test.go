package interaction

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func TestProposalAdmissionSurvivesScheduling(t *testing.T) {
	checked := 0
	tools := concurrentToolSetTest(t, 2, inputValidatorTool{validate: func([]byte) error {
		checked++
		return nil
	}})
	d := must(newDefinition(Config{Name: "test.schedule", Description: "Schedule the admitted calls.", Tools: tools}))
	e := must(d.Start(testPayload()))
	start := testTurn(1)
	if _, err := e.Step(t.Context(), start); err != nil {
		t.Fatal(err)
	}
	turn := testTurn(2)
	response := callResponse(requested("checked", "a"), requested("checked", "b"))
	turn.Inbox = must(run.NewInbox(run.Completion{Effect: start.EffectID(0), Outcome: must((resultEnvelope{ModelResult: response}).settlement())}))
	transition, err := e.Step(t.Context(), turn)
	effects := transition.Effects()
	if err != nil || len(effects) != 2 || checked != 2 {
		t.Fatalf("scheduling produced %d effects, %d input validations in total, error %v", len(effects), checked, err)
	}
	for index, effect := range effects {
		envelope := must(decodeEffect(effect.Payload()))
		if envelope.ToolCall == nil || envelope.ToolCall.Call != *response.Message.Parts[index].ToolCall {
			t.Fatalf("effect %d did not preserve its admitted call", index)
		}
	}
	checked = 0
	snapshot := must(e.Snapshot())
	restored := must(d.Restore(t.Context(), statePoint(snapshot)))
	if checked != 2 {
		t.Fatalf("restoring an active window ran %d validations, want 2", checked)
	}
	if !snapshot.Payload().Equal(must(restored.Snapshot()).Payload()) {
		t.Fatal("rebuilding proposal admission changed the recorded state")
	}
}

func admittedRound(t testing.TB, d *definition, response *chat.Response) *toolRound {
	t.Helper()
	calls := newProposal(1, response.Message)
	if rejection := must(calls.admit(t.Context(), d.tools, nil)); rejection != "" {
		t.Fatal(rejection)
	}
	return newToolRound(response, calls)
}

func wideRound(t testing.TB, build run.Build, kind string, count int) (ToolSet, *chat.Response) {
	t.Helper()
	calls := make([]chat.ToolCall, count)
	if kind == "delegate" {
		for i := range calls {
			calls[i] = chat.ToolCall{ID: fmt.Sprint(i), Name: "worker", Arguments: fmt.Sprintf("{\"value\":%d}", i)}
		}
		worker := compiledDelegate(t, build, "worker", func(input delegateValue) (delegateValue, error) { return input, nil })
		return delegateSetTest(t, worker), callResponse(calls...)
	}
	for i := range calls {
		calls[i] = requested("echo", fmt.Sprint(i))
	}
	echo := scriptTool{name: "echo", invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
		return tool.Result{Output: tool.NewTextOutput("done")}, nil
	}}
	if kind == "serial" {
		return toolSetTest(t, echo), callResponse(calls...)
	}
	echo.classify = func(tool.Invocation) (string, bool) {
		if kind == "shared" {
			return "shared", true
		}
		return "", true
	}
	return concurrentToolSetTest(t, count, echo), callResponse(calls...)
}

func BenchmarkProposalScheduling(b *testing.B) {
	for _, kind := range []string{"independent", "shared", "serial", "delegate"} {
		for _, count := range []int{4, 64} {
			b.Run(fmt.Sprintf("%s/%d", kind, count), func(b *testing.B) {
				tools, response := wideRound(b, conformancetest.Build, kind, count)
				d := must(newDefinition(Config{Name: "test.schedule", Description: "Admit a proposal and start its calls.", Tools: tools}))
				turn := testTurn(2)
				b.ReportAllocs()
				var launched run.Transition
				for b.Loop() {
					e := execution{definition: d, state: executionState{ModelCallCount: 1, ToolRound: admittedRound(b, d, response)}}
					var err error
					launched, err = e.advanceRound(b.Context(), turn, nil)
					if err != nil {
						b.Fatal(err)
					}
				}
				want := count
				if kind == "serial" || kind == "shared" {
					want = 1
				}
				if got := launched.EffectCount(); got != want {
					b.Fatalf("declared %d effects, want %d", got, want)
				}
			})
		}
	}
}

func BenchmarkAdmissionToLastCall(b *testing.B) {
	for _, size := range []int{16, 4096} {
		b.Run(fmt.Sprintf("shared/%d", size), func(b *testing.B) {
			tools := concurrentToolSetTest(b, 8, scriptTool{name: "echo", classify: func(tool.Invocation) (string, bool) { return "shared", true }})
			d := must(newDefinition(Config{Name: "test.schedule", Description: "Inspect all shared calls.", Tools: tools}))
			result := succeededCallResult(tool.NewTextOutput("done"))
			calls := make([]chat.ToolCall, 32)
			for i := range calls {
				calls[i] = chat.ToolCall{ID: fmt.Sprint(i), Name: "echo", Arguments: `{"call":"` + strings.Repeat("a", size) + `"}`}
			}
			response := callResponse(calls...)
			b.ReportAllocs()
			for b.Loop() {
				round := admittedRound(b, d, response)
				for !round.finished() {
					effects, err := round.start(b.Context(), testTurn(2), nil, d.tools)
					if err != nil || len(effects) != 1 {
						b.Fatal(len(effects), err)
					}
					round.Calls[len(round.Calls)-1] = callState{Result: &result}
				}
			}
		})
	}
}
