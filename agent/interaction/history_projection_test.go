package interaction

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func toolRoundHistory(t testing.TB, rounds int) (*run.Runtime, run.Program[Input, Output], run.Log) {
	t.Helper()
	store := run.NewMemoryStore()
	runtime := conformancetest.Runtime(t, run.Config{Store: store})
	echo := scriptTool{name: "echo", invoke: func(_ context.Context, input tool.Invocation) (tool.Result, error) {
		return tool.Result{Output: tool.NewTextOutput(requestedCall(input))}, nil
	}}
	models := 0
	model := chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		models++
		if models <= rounds {
			return callResponse(requested("echo", fmt.Sprintf("call-%d", models))), nil
		}
		return finalResponse("done"), nil
	})
	program := compileTest(t, runtime, Config{Model: CallModel(model), Tools: toolSetTest(t, echo)})
	handle := startInteraction(t, runtime, program)
	awaitOutput(t, handle)
	return runtime, program, must(runtime.History(t.Context(), handle.ID()))
}

func roundEntries(rounds []RoundResults) [][]ResultEntry {
	entries := make([][]ResultEntry, len(rounds))
	for index, round := range rounds {
		entries[index] = round.Entries()
	}
	return entries
}

func TestHistoryProjectionSeparatesStoresWithIdenticalCoordinates(t *testing.T) {
	first := conformancetest.Runtime(t, run.Config{Store: run.NewMemoryStore()})
	second := conformancetest.Runtime(t, run.Config{Store: run.NewMemoryStore()})
	echo := scriptTool{name: "echo", invoke: func(_ context.Context, input tool.Invocation) (tool.Result, error) {
		return tool.Result{Output: tool.NewTextOutput(requestedCall(input))}, nil
	}}
	replies := []*chat.Response{
		callResponse(requested("echo", "red")), finalResponse("done"),
		callResponse(requested("echo", "blue")), finalResponse("done"),
	}
	model := chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		reply := replies[0]
		replies = replies[1:]
		return reply, nil
	})
	program := compileTest(t, first, Config{Model: CallModel(model), Tools: toolSetTest(t, echo)})
	history := func(runtime *run.Runtime) run.Log {
		handle := startInteraction(t, runtime, program)
		awaitOutput(t, handle)
		return must(runtime.History(t.Context(), handle.ID()))
	}
	a, b := history(first), history(second)
	if a.Root != b.Root || a.Head() != b.Head() || a.Epoch() != b.Epoch() {
		t.Fatalf("history coordinates = %v/%d/%v and %v/%d/%v, want them equal", a.Root, a.Head(), a.Epoch(), b.Root, b.Head(), b.Epoch())
	}
	for _, test := range []struct {
		log  run.Log
		want string
	}{{a, "red"}, {b, "blue"}, {a, "red"}} {
		rounds := must(ProjectHistory(test.log, program.Ref())).SettledResults()
		if got := rounds[0].Entries()[0].Call.ID; got != test.want {
			t.Fatalf("tool call = %q, want %q", got, test.want)
		}
	}
}

func TestHistoryProjectionOwnsOneSnapshot(t *testing.T) {
	_, program, log := toolRoundHistory(t, 3)
	projection := must(ProjectHistory(log, program.Ref()))
	rounds := projection.SettledResults()
	if len(rounds) != 3 {
		t.Fatalf("complete history projected %d rounds", len(rounds))
	}
	want := roundEntries(rounds)
	rounds[0] = RoundResults{}
	log.Entries[2].LSN++
	if _, err := ProjectHistory(log, program.Ref()); err == nil {
		t.Fatal("an invalid prefix reused a projected history")
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if got := roundEntries(projection.SettledResults()); !reflect.DeepEqual(got, want) {
				t.Errorf("concurrent snapshot read = %v, want %v", got, want)
			}
		})
	}
	wg.Wait()
}

func TestHistoryProjectionAttributesEachToolEffectToItsProposal(t *testing.T) {
	_, program, log := toolRoundHistory(t, 2)
	projection := must(ProjectHistory(log, program.Ref()))
	var attributed []string
	for _, intent := range loggedIntents(log) {
		attribution, found := projection.ToolAttribution(intent.ID)
		if _, isTool := must(DecodeDispatchIntent(intent.Effect)).(ToolCallIntent); isTool != found {
			t.Fatalf("Effect %s attributed=%t, Tool call=%t", intent.ID, found, isTool)
		}
		if found {
			if attribution.Reference() != intent.ID || attribution.ToolCallIndex() != 0 || attribution.ModelEffectID().Process != intent.ID.Process {
				t.Fatalf("Effect %s attributed to %+v", intent.ID, attribution)
			}
			attributed = append(attributed, fmt.Sprintf("%d:%s", attribution.ModelCallSequence(), attribution.ToolCall().ID))
		}
	}
	if want := []string{"1:call-1", "2:call-2"}; !reflect.DeepEqual(attributed, want) {
		t.Fatalf("attributions = %v, want %v", attributed, want)
	}
}

type approvedCallHistory struct {
	program    run.ProgramRef
	researcher run.ProgramRef
	log        run.Log
}

func recordApprovedCall(t *testing.T) approvedCallHistory {
	t.Helper()
	runtime := conformancetest.Runtime(t, run.Config{Store: run.NewMemoryStore()})
	echo := scriptTool{name: "echo", invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
		return tool.Result{Output: tool.NewTextOutput("found")}, nil
	}}
	question := must(newInputRequest([]byte(`"Approve?"`), []byte(`{"type":"boolean"}`), []byte(`null`)))
	ask := scriptTool{name: "ask", invoke: func(_ context.Context, invocation tool.Invocation) (tool.Result, error) {
		if _, resumed := invocation.Continuation(); !resumed {
			return tool.Result{InputRequest: &question}, nil
		}
		return tool.Result{Output: tool.NewTextOutput("approved")}, nil
	}}
	calling := func(first *chat.Response, err error) ModelSource {
		return CallModel(chat.ModelFunc(func(ctx context.Context, _ *chat.Request) (*chat.Response, error) {
			if current, _ := ModelInvocationFromContext(ctx); current.Intent().Sequence == 1 {
				return first, err
			}
			return finalResponse("done"), nil
		}))
	}
	researcher := compileTest(t, runtime, Config{Tools: toolSetTest(t, echo), Model: calling(callResponse(requested("echo", "lookup")), nil)})
	research := must(NewDelegate(DelegateConfig{Name: "research", Description: "Research the question.", Child: run.ChildBinding{Program: researcher.Erase()}}))
	program := compileTest(t, runtime, Config{
		Tools: must(NewToolSet(ToolSetConfig{Entries: []ToolEntry{{Tool: ask}, {Delegate: research}}})),
		Model: calling(nil, errors.New("acknowledgment lost")),
	})
	handle := startInteraction(t, runtime, program)
	lost := awaitUnknownModel(t, runtime, handle.ID())
	proposal := callResponse(chat.ToolCall{ID: "research", Name: "research", Arguments: string(testPayload().JSON())}, requested("ask", "approval"))
	if err := handle.ResolveUnknownEffect(t.Context(), lost.ID(), must(SettleModelResult(program, lost, proposal))); err != nil {
		t.Fatal(err)
	}
	var pending PendingToolInput
	awaitInspection(t, runtime, handle.ID(), func(view run.TreeInspection) bool {
		inputs := PendingToolInputs(program, view)
		if len(inputs) != 1 {
			return false
		}
		pending = inputs[0]
		return true
	})
	if err := handle.Answer(t.Context(), pending.WaitID(), true); err != nil {
		t.Fatal(err)
	}
	awaitOutput(t, handle)
	return approvedCallHistory{program: program.Ref(), researcher: researcher.Ref(), log: must(runtime.History(t.Context(), handle.ID()))}
}

func TestHistoryProjectionReportsEveryCallWithItsLastOutcome(t *testing.T) {
	recorded := recordApprovedCall(t)
	var history *HistoryProjection
	var progress []string
	for index, entry := range recorded.log.Entries {
		switch entry.Record.(type) {
		case run.Stepped, run.EffectSettled:
		default:
			continue
		}
		history = must(ProjectHistory(run.Log{Root: recorded.log.Root, Entries: recorded.log.Entries[:index+1]}, recorded.program))
		var calls []string
		settled := 0
		for _, call := range history.ModelCalls() {
			var outcome ModelOutcome
			if call.Settlement != nil {
				outcome = call.Settlement.Outcome
				settled++
			}
			calls = append(calls, fmt.Sprintf("model %d %s", call.Sequence, outcome))
		}
		for _, call := range history.ToolCalls() {
			calls = append(calls, fmt.Sprintf("%s %s", call.Call.Name, call.Outcome()))
		}
		progress = append(progress, strings.Join(calls, ", "))
		if usage := must(history.UsageEntries()); len(usage) != settled {
			t.Fatalf("%d settled model calls reported %+v", settled, usage)
		}
	}
	want := []string{
		"model 1 invalid",
		"model 1 unknown",
		"model 1 succeeded",
		"model 1 succeeded, ask invalid",
		"model 1 succeeded, ask input_required",
		"model 1 succeeded, ask input_required, ask invalid",
		"model 1 succeeded, ask input_required, ask succeeded",
		"model 1 succeeded, model 2 invalid, ask input_required, ask succeeded",
		"model 1 succeeded, model 2 succeeded, ask input_required, ask succeeded",
	}
	if got := slices.Compact(progress); !slices.Equal(got, want) {
		t.Fatalf("calls over the committed history = %q, want %q", got, want)
	}
	if calls := history.ToolCalls(); calls[0].ContinuationOf.Valid() || calls[1].ContinuationOf != calls[0].EffectID {
		t.Fatalf("continuation = %+v", calls)
	}
}

func TestHistoryProjectionRefusesADispatchOfNothingRecorded(t *testing.T) {
	recorded := recordApprovedCall(t)
	programs := []run.ProgramRef{recorded.program, recorded.researcher}
	history := must(ProjectHistory(recorded.log, programs...))
	models := history.ModelCalls()
	var foreign, continuation ToolCall
	for _, call := range history.ToolCalls() {
		if call.EffectID.Process != recorded.log.Root {
			foreign = call
		} else if call.ContinuationOf.Valid() {
			continuation = call
		}
	}
	resume := func(reference run.EffectID) run.Effect {
		resumed := toolDispatch{ToolCallIntent: continuation.ToolCallIntent, Resume: &toolResume{
			InputRequest:  must(newInputRequest([]byte(`"Approve?"`), []byte(`{"type":"boolean"}`), []byte(`null`))),
			InputResponse: []byte(`true`),
		}}
		resumed.ContinuationOf = reference
		return must(resumed.effect(toolManifest{}))
	}
	unproposed := must((toolDispatch{ToolCallIntent: ToolCallIntent{ModelCallSequence: 1, Call: requested("ask", "unproposed")}}).effect(toolManifest{}))
	unprepared := must((effectEnvelope{ModelCall: &modelDispatch{
		ModelCallIntent: ModelCallIntent{Sequence: 1, PreparedBy: run.EffectPosition{Step: 1}}, Context: wholeContext(testInput()),
	}}).effect(unrepeatable))
	unheard := wholeContext(testInput())
	unheard.Keep = 9
	unheardCall := must((effectEnvelope{ModelCall: &modelDispatch{ModelCallIntent: ModelCallIntent{Sequence: 1}, Context: unheard}}).effect(unrepeatable))
	unheardPreparation := must((effectEnvelope{Preparation: &preparationDispatch{Sequence: 1, Context: unheard}}).effect(unrepeatable))
	delegated := must(run.NewChildStartEffect(run.ChildSpec{Key: must(run.ParseChildKey("research")), Program: recorded.researcher, Input: testPayload()}))
	for _, row := range []struct {
		name       string
		at         run.EffectID
		dispatched run.Effect
	}{
		{"a continuation of a model call", continuation.EffectID, resume(models[0].EffectID)},
		{"a continuation of a delegated child", continuation.EffectID, resume(history.DelegateAttributions()[0].Reference())},
		{"a continuation of a call of another process", continuation.EffectID, resume(foreign.EffectID)},
		{"a continuation of itself", continuation.EffectID, resume(continuation.EffectID)},
		{"a call before any response", models[0].EffectID, unproposed},
		{"a call after the last one its response proposed", models[len(models)-1].EffectID, unproposed},
		{"a model call without its preparation", models[0].EffectID, unprepared},
		{"a model call that keeps messages nobody sent", models[0].EffectID, unheardCall},
		{"a preparation that keeps messages nobody sent", models[0].EffectID, unheardPreparation},
		{"a delegate before any response", models[0].EffectID, delegated},
		{"no operation", models[0].EffectID, must(run.NewDispatcherEffect(must(run.EncodePayload(struct{}{})), unrepeatable))},
	} {
		t.Run(row.name, func(t *testing.T) {
			last := slices.IndexFunc(recorded.log.Entries, func(entry run.Entry) bool {
				step, ok := entry.Record.(run.Stepped)
				return ok && step.Process == row.at.Process && step.Step == row.at.Step
			})
			broken := replaceLoggedEffect(t, run.Log{Root: recorded.log.Root, Entries: recorded.log.Entries[:last+1]}, row.at, row.dispatched)
			if _, err := ProjectHistory(broken, programs...); !errors.Is(err, ErrInvalidProtocol) {
				t.Fatalf("the projection invented what %s belongs to: %v", row.at, err)
			}
		})
	}
}

func BenchmarkSettledResultsReread(b *testing.B) {
	const rounds = 16
	_, program, log := toolRoundHistory(b, rounds)
	projection := must(ProjectHistory(log, program.Ref()))
	if got := projection.SettledResults(); len(got) != rounds {
		b.Fatalf("got %d rounds, want %d", len(got), rounds)
	}
	b.ReportAllocs()
	for b.Loop() {
		results := projection.SettledResults()
		if len(results) != rounds {
			b.Fatalf("reread returned %d rounds", len(results))
		}
	}
}

func BenchmarkWideRoundProjection(b *testing.B) {
	for _, kind := range []string{"independent", "delegate"} {
		for _, count := range []int{4, 64} {
			b.Run(fmt.Sprintf("%s/%d", kind, count), func(b *testing.B) {
				runtime := conformancetest.Runtime(b, run.Config{Store: run.NewMemoryStore()})
				tools, proposal := wideRound(b, runtime.Build(), kind, count)
				replies := []*chat.Response{proposal, finalResponse("done")}
				program := compileTest(b, runtime, Config{Tools: tools, Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
					reply := replies[0]
					replies = replies[1:]
					return reply, nil
				}))})
				handle := startInteraction(b, runtime, program)
				awaitOutput(b, handle)
				log := must(runtime.History(b.Context(), handle.ID()))
				b.ReportAllocs()
				for b.Loop() {
					if rounds := must(ProjectHistory(log, program.Ref())).SettledResults(); len(rounds) != 1 || len(rounds[0].Entries()) != count {
						b.Fatal("the projection lost part of the round")
					}
				}
			})
		}
	}
}
