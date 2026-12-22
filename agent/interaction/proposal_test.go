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
	transition, err := e.Step(t.Context(), turn)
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
	snapshot := mustValue(e.Snapshot())
	restored := mustValue(d.Restore(t.Context(), runtest.RestorePoint(snapshot, testTurn(1).Process, turn.EffectID(0).Position(), turn.EffectID(1).Position())))
	if checked != 2 {
		t.Fatalf("restoring an active window ran %d validations, want 2", checked)
	}
	if !snapshot.Payload().Equal(mustValue(restored.Snapshot()).Payload()) {
		t.Fatal("rebuilding proposal admission changed the recorded state")
	}
}

func admittedRound(t testing.TB, d *definition, response *chat.Response) *toolCallRound {
	t.Helper()
	calls := mustValue(d.tools.propose(response.Message, nil))
	if rejection := mustValue(calls.admit(t.Context(), d, 1)); rejection != "" {
		t.Fatal(rejection)
	}
	return &toolCallRound{Response: response, calls: calls}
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
				turn := testTurn(2)
				b.ReportAllocs()
				var launched run.Transition
				for b.Loop() {
					e := execution{definition: d, state: executionState{ModelCallCount: 1}}
					var err error
					launched, err = e.advanceRound(b.Context(), turn, admittedRound(b, d, response), 0)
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
			b.ReportAllocs()
			for b.Loop() {
				round := admittedRound(b, d, response)
				for len(round.Results) < len(calls) {
					window, err := round.nextWindow(b.Context(), d)
					if err != nil || len(window) != 1 {
						b.Fatal(err)
					}
					round.Results = append(round.Results, result)
				}
			}
		})
	}
}
