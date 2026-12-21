package interaction

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func TestProposalAdmissionSurvivesScheduling(t *testing.T) {
	for _, restore := range []bool{false, true} {
		t.Run(fmt.Sprintf("restore=%t", restore), func(t *testing.T) {
			checked := 0
			tools := concurrentToolSetTest(t, 2, inputValidatorTool{validate: func([]byte) error {
				checked++
				return nil
			}})
			d := mustValue(newDefinition(Config{Name: "test.schedule", Description: "Schedule the admitted calls.", Tools: tools}))
			e := &execution{definition: d, state: executionState{WorkingContext: workingContext{Input: testInput()}}}
			start := testTurn(1)
			if _, err := e.Step(t.Context(), start); err != nil {
				t.Fatal(err)
			}
			turn := testTurn(2)
			response := callResponse(requested("checked", "a"), requested("checked", "b"))
			turn.Messages = mustValue(run.NewInbox(run.Completion{Effect: start.EffectID(0), Outcome: mustValue((resultEnvelope{ModelResult: response}).settlement())}))
			if _, err := e.Step(t.Context(), turn); err != nil {
				t.Fatal(err)
			}
			if checked != 2 {
				t.Fatalf("admission ran %d validations, want 2", checked)
			}
			var ready run.Execution = e
			if restore {
				checked = 0
				snapshot := mustValue(e.Snapshot())
				ready = mustValue(d.Restore(t.Context(), run.RestorePoint{State: snapshot}))
				if restored := mustValue(ready.Snapshot()); !snapshot.Payload().Equal(restored.Payload()) {
					t.Fatal("rebuilding proposal admission changed the recorded state")
				}
				if checked != 2 {
					t.Fatalf("restore ran %d validations, want 2", checked)
				}
			}
			transition, err := ready.Step(t.Context(), testTurn(3))
			effects := transition.Effects()
			if err != nil || len(effects) != 2 || checked != 2 {
				t.Fatalf("scheduling produced %d effects, %d input validations in total, error %v", len(effects), checked, err)
			}
			for index, effect := range effects {
				envelope := mustValue(decodeEffect(effect.Payload()))
				if envelope.ToolCall == nil || envelope.ToolCall.Call != *response.Message.Parts[index].ToolCall {
					t.Fatalf("effect %d did not preserve its admitted call", index)
				}
			}
			checked = 0
			_ = mustValue(d.Restore(t.Context(), runtest.RestorePoint(mustValue(ready.Snapshot()), testTurn(1).Process, testTurn(3).EffectID(0).Position(), testTurn(3).EffectID(1).Position())))
			if checked != 2 {
				t.Fatalf("restoring an active window ran %d validations, want 2", checked)
			}
		})
	}
}

func BenchmarkProposalScheduling(b *testing.B) {
	for _, kind := range []string{"independent", "shared", "serial", "delegate"} {
		for _, count := range []int{4, 64} {
			b.Run(fmt.Sprintf("%s/%d", kind, count), func(b *testing.B) {
				config := Config{Name: "test.schedule", Description: "Admit and open the next batch."}
				calls := make([]chat.ToolCall, count)
				if kind == "delegate" {
					config.Delegates = []Delegate{compiledDelegate(b, conformancetest.Compiler(b), "worker", func(input delegateValue) (delegateValue, error) { return input, nil })}
					for i := range calls {
						calls[i] = chat.ToolCall{ID: fmt.Sprint(i), Name: "worker", Arguments: fmt.Sprintf("{\"value\":%d}", i)}
					}
				} else {
					script := scriptTool{name: "echo"}
					if kind == "serial" {
						config.Tools = toolSetTest(b, script)
					} else {
						script.classify = func(tool.Invocation) (string, bool) {
							if kind == "shared" {
								return "shared", true
							}
							return "", true
						}
						config.Tools = concurrentToolSetTest(b, count, script)
					}
					for i := range calls {
						calls[i] = requested("echo", fmt.Sprint(i))
					}
				}
				d := mustValue(newDefinition(config))
				response := callResponse(calls...)
				input := testInput()
				turn := testTurn(3)
				b.ReportAllocs()
				var launched run.Transition
				for b.Loop() {
					e := execution{definition: d, state: executionState{WorkingContext: workingContext{Input: input}, ModelCallCount: 1, ToolRound: &toolCallRound{Response: response}}}
					if err := e.state.validate(b.Context(), d, run.RestorePoint{}); err != nil {
						b.Fatal(err)
					}
					var err error
					launched, err = e.Step(b.Context(), turn)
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

func BenchmarkAdmissionToLastWindow(b *testing.B) {
	for _, size := range []int{16, 4096} {
		b.Run(fmt.Sprintf("shared/%d", size), func(b *testing.B) {
			tools := concurrentToolSetTest(b, 8, scriptTool{name: "echo", classify: func(tool.Invocation) (string, bool) { return "shared", true }})
			d := mustValue(newDefinition(Config{Name: "test.schedule", Description: "Inspect all shared calls.", Tools: tools}))
			result := succeededCallResult(tool.NewTextOutput("done"))
			calls := make([]chat.ToolCall, 32)
			for i := range calls {
				calls[i] = chat.ToolCall{ID: fmt.Sprint(i), Name: "echo", Arguments: `{"call":"` + strings.Repeat("a", size) + `"}`}
			}
			response := callResponse(calls...)
			input := testInput()
			b.ReportAllocs()
			for b.Loop() {
				round := &toolCallRound{Response: response}
				state := executionState{WorkingContext: workingContext{Input: input}, ModelCallCount: 1, ToolRound: round}
				if err := state.validate(b.Context(), d, run.RestorePoint{}); err != nil {
					b.Fatal(err)
				}
				for !round.answered() {
					window, err := round.batchWindow(b.Context(), d)
					if err != nil || len(window) != 1 {
						b.Fatal(err)
					}
					round.Results = append(round.Results, result)
				}
			}
		})
	}
}
