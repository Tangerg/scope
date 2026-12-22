package interaction

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Tangerg/scope/jsonschema"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func admittedCalls(t testing.TB, manifest toolManifest, calls ...chat.ToolCall) []proposedCall {
	t.Helper()
	p := mustValue(manifest.propose(callResponse(calls...).Message, nil))
	if rejection, err := p.admit(t.Context(), &definition{tools: manifest}, 1); err != nil || rejection != "" {
		t.Fatalf("admission: %q %v", rejection, err)
	}
	return p
}

func TestToolSchedulingUsesOnlyTheNextExclusiveBoundary(t *testing.T) {
	for _, row := range []struct {
		name     string
		classify func(tool.Invocation) (string, bool)
		calls    []chat.ToolCall
		count    int
	}{
		{"undeclared capability", nil, []chat.ToolCall{requested("echo", "a"), requested("echo", "b")}, 1},
		{"exclusive declaration", func(tool.Invocation) (string, bool) { return "", false }, []chat.ToolCall{requested("echo", "a"), requested("echo", "b")}, 1},
		{"same resource", func(tool.Invocation) (string, bool) { return "shared", true }, []chat.ToolCall{requested("echo", "a"), requested("echo", "b")}, 1},
		{"independent resources", func(tool.Invocation) (string, bool) { return "", true }, []chat.ToolCall{requested("echo", "a"), requested("echo", "b")}, 2},
		{"unknown next binding", func(tool.Invocation) (string, bool) { return "", true }, []chat.ToolCall{requested("echo", "a"), requested("missing", "b")}, 0},
		{"invalid arguments do not authorize overlap", func(tool.Invocation) (string, bool) { return "", true }, []chat.ToolCall{requested("echo", "a"), {Name: "echo", ID: "b", Arguments: `{"invalid":true}`}}, 0},
	} {
		t.Run(row.name, func(t *testing.T) {
			executable := scriptTool{name: "echo", classify: row.classify}
			set := toolSetTest
			if row.classify != nil {
				set = func(t testing.TB, tools ...tool.Tool) ToolSet { return concurrentToolSetTest(t, 0, tools...) }
			}
			manifest := set(t, executable).manifest()
			p := mustValue(manifest.propose(callResponse(row.calls...).Message, nil))
			rejection, err := p.admit(t.Context(), &definition{tools: manifest}, 1)
			if err != nil || (rejection != "") != (row.count == 0) {
				t.Fatalf("admission: %q %v", rejection, err)
			}
			if rejection != "" {
				return
			}
			count, err := manifest.concurrentBatchEnd(t.Context(), p)
			if err != nil || count != row.count {
				t.Fatalf("batch size=%d, error=%v", count, err)
			}
		})
	}
	var inspections int
	manifest := concurrentToolSetTest(t, 0, scriptTool{name: "echo", classify: func(tool.Invocation) (string, bool) { inspections++; return "shared", true }}).manifest()
	calls := make([]chat.ToolCall, 100)
	for index := range calls {
		calls[index] = requested("echo", strconv.Itoa(index))
	}
	remaining := admittedCalls(t, manifest, calls...)
	for len(remaining) != 0 {
		count := mustValue(manifest.concurrentBatchEnd(t.Context(), remaining))
		remaining = remaining[count:]
	}
	if inspections != 199 {
		t.Fatalf("exclusive scheduling inspected beyond its boundary: %d", inspections)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := manifest.concurrentBatchEnd(ctx, admittedCalls(t, manifest, requested("echo", "a"))); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled classification continued", err)
	}
	panicking := concurrentToolSetTest(t, 0, scriptTool{name: "echo", classify: func(tool.Invocation) (string, bool) { panic("classifier defect") }}).manifest()
	if _, err := panicking.concurrentBatchEnd(t.Context(), admittedCalls(t, panicking, requested("echo", "a"))); err == nil || !strings.Contains(err.Error(), "classifier defect") {
		t.Fatal("classifier panic did not remain an explicit failure", err)
	}
}

func TestMixedCallsLaunchInTheProposedBatches(t *testing.T) {
	store := run.NewMemoryStore()
	runtime := conformancetest.Runtime(t, run.Config{Store: store, CheckpointInterval: 1})
	delegate := compiledDelegate(t, runtime.Compiler(), "worker", func(input delegateValue) (delegateValue, error) { return input, nil })
	echo := scriptTool{name: "echo", invoke: func(_ context.Context, input tool.Invocation) (tool.Result, error) {
		return tool.Result{Output: tool.NewTextOutput(requestedCall(input))}, nil
	}}
	calls := []chat.ToolCall{
		{ID: "first", Name: "worker", Arguments: `{"value":1}`},
		{ID: "second", Name: "worker", Arguments: `{"value":2}`},
		requested("echo", "ordinary"),
		{ID: "last", Name: "worker", Arguments: `{"value":3}`},
	}
	modelCalls := 0
	program := compileTest(t, runtime, Config{Delegates: []Delegate{delegate}, Tools: toolSetTest(t, echo), Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		modelCalls++
		if modelCalls == 1 {
			return callResponse(calls...), nil
		}
		return finalResponse("done"), nil
	}))})
	handle := startInteraction(t, runtime, program)
	if output := awaitOutput(t, handle); output.ModelCalls != 2 {
		t.Fatalf("model calls = %d", output.ModelCalls)
	}
	log := mustValue(runtime.History(t.Context(), handle.ID()))
	for _, entry := range log.Entries {
		if step, ok := entry.Record.(run.Stepped); ok && step.Transition.Kind() == run.TransitionKindContinue {
			t.Fatalf("Step %d spent a commit without declaring the next operation", step.Step)
		}
	}
	rounds := mustValue(mustValue(NewHistoryProjector(program)).Project(log)).SettledResults()
	if len(rounds) != 1 || !rounds[0].Complete() || rounds[0].CallCount() != uint32(len(calls)) {
		t.Fatal("mixed round did not complete all four calls")
	}
	entries := rounds[0].Entries()
	for i, entry := range entries {
		if entry.Call != calls[i] || entry.ToolCallIndex != uint32(i) || entry.Disposition != ResultSucceeded {
			t.Fatalf("entry %d lost its call or result: %+v", i, entry)
		}
	}
	a, b, toolRef, last := entries[0].Reference, entries[1].Reference, entries[2].Reference, entries[3].Reference
	if a.Step != b.Step || a.Index != 0 || b.Index != 1 || b.Step >= toolRef.Step || toolRef.Step >= last.Step {
		t.Fatalf("unexpected launch groups: %v %v %v %v", a, b, toolRef, last)
	}
}

func TestConcurrentToolCompletionRetainsTheProviderOrder(t *testing.T) {
	store := run.NewMemoryStore()
	runtime := conformancetest.Runtime(t, run.Config{Store: store})
	release := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	started := make(chan tool.Invocation, 2)
	executable := scriptTool{name: "echo", direct: true, classify: func(tool.Invocation) (string, bool) { return "", true }, invoke: func(ctx context.Context, input tool.Invocation) (tool.Result, error) {
		started <- input
		if requestedCall(input) == "first" {
			select {
			case <-release:
			case <-ctx.Done():
				return tool.Result{}, ctx.Err()
			}
		}
		return tool.Result{Output: tool.NewTextOutput(requestedCall(input))}, nil
	}}
	program := compileTest(t, runtime, Config{Tools: concurrentToolSetTest(t, 2, executable), Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		return callResponse(requested("echo", "first"), requested("echo", "second")), nil
	}))})
	handle := startInteraction(t, runtime, program)
	ctx, cancel := context.WithTimeout(t.Context(), interactionTestTimeout)
	defer cancel()
	var first, second tool.IdempotencyKey
	for range 2 {
		select {
		case input := <-started:
			if requestedCall(input) == "first" {
				first = input.IdempotencyKey()
			} else {
				second = input.IdempotencyKey()
			}
		case <-ctx.Done():
			t.Fatal("independent tool calls did not overlap", ctx.Err())
		}
	}
	log := awaitLog(t, runtime, handle.ID(), func(log run.Log) bool {
		for _, entry := range log.Entries {
			if settled, ok := entry.Record.(run.EffectSettled); ok && idempotencyKey(settled.ID) == second {
				return true
			}
		}
		return false
	})
	rounds := mustValue(mustValue(NewHistoryProjector(program)).Project(log)).SettledResults()
	if len(rounds) != 1 || rounds[0].Complete() || len(rounds[0].Entries()) != 1 || rounds[0].Entries()[0].ToolCallIndex != 1 || idempotencyKey(rounds[0].Entries()[0].Reference) != second {
		t.Fatal("an early second result changed the provider's proposal indexes")
	}
	if reference, found := rounds[0].Reference(0); !found || idempotencyKey(reference) != first {
		t.Fatal("an unfinished sibling lost its committed effect identity")
	}
	releaseOnce.Do(func() { close(release) })
	output := awaitOutput(t, handle)
	if len(output.DirectToolResults) != 2 || output.DirectToolResults[0].ID != "first" || output.DirectToolResults[1].ID != "second" {
		t.Fatal("completion order changed the final proposal order")
	}
}

type inputValidatorTool struct {
	called   *atomic.Bool
	validate func([]byte) error
}

func (i inputValidatorTool) Definition() tool.Definition {
	return tool.Definition{Name: "checked", Description: "Validate inputs before effects.", InputSchema: jsonschema.MustParse([]byte(objectToolSchema))}
}

func (i inputValidatorTool) Call(context.Context, tool.Invocation) (tool.Result, error) {
	i.called.Store(true)
	return tool.Result{Output: tool.NewTextOutput("must not execute")}, nil
}

func (i inputValidatorTool) InputValidator() func([]byte) error {
	if i.validate != nil {
		return i.validate
	}
	return func([]byte) error { panic("private-validator-detail") }
}

func (i inputValidatorTool) ConcurrencyPolicy() func(tool.Invocation) (string, bool) {
	return func(tool.Invocation) (string, bool) { return "", true }
}

type rejectingAdmissionTool struct{ scriptTool }

func (rejectingAdmissionTool) InputValidator() func([]byte) error {
	return func([]byte) error {
		rejection, err := tool.NewInputRejection(tool.InputRejectionConfig{Message: "input is outside the tool's domain", Cause: errors.New("private admission detail")})
		if err != nil {
			return err
		}
		return rejection
	}
}

// One inadmissible call rejects the whole proposal: no valid sibling runs and no
// tool intent is committed, whatever the reason for the rejection.
func TestProposalAdmissionRejectsTheWholeBatchBeforeAnyToolEffect(t *testing.T) {
	for name, invalid := range map[string]chat.ToolCall{
		"arguments outside the schema": {ID: "second", Name: "write", Arguments: `{"unexpected":true}`},
		"malformed arguments":          {ID: "second", Name: "write", Arguments: `{"partial":`},
		"unknown tool":                 requested("absent", "second"),
		"input validator rejection":    requested("checked", "second"),
	} {
		t.Run(name, func(t *testing.T) {
			runtime := conformancetest.Runtime(t, run.Config{})
			var writes atomic.Int32
			write := scriptTool{name: "write", invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
				writes.Add(1)
				return tool.Result{}, nil
			}}
			checked := rejectingAdmissionTool{scriptTool: scriptTool{name: "checked", invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
				t.Error("rejected input reached execution")
				return tool.Result{}, nil
			}}}
			models := 0
			program := compileTest(t, runtime, Config{Tools: toolSetTest(t, write, checked), Model: CallModel(chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
				models++
				if models == 1 {
					return callResponse(requested("write", "first"), invalid), nil
				}
				for _, part := range request.Messages[len(request.Messages)-1].Parts {
					if part.ToolResult == nil || !part.ToolResult.IsError {
						return nil, errors.New("admission did not reject the whole proposal")
					}
				}
				return finalResponse("corrected"), nil
			}))})
			handle := startInteraction(t, runtime, program)
			if output := awaitOutput(t, handle); writes.Load() != 0 || models != 2 || output.ModelResponse.Text() != "corrected" {
				t.Fatalf("admission ran a valid prefix: writes=%d models=%d", writes.Load(), models)
			}
			for _, intent := range loggedIntents(mustValue(runtime.History(t.Context(), handle.ID()))) {
				if _, isTool := mustValue(DecodeDispatchIntent(intent.Effect)).(ToolCallIntent); isTool {
					t.Fatal("rejected proposal committed a tool intent")
				}
			}
		})
	}
}

func TestInputValidatorDefectCannotExecuteOrLeakToModelFeedback(t *testing.T) {
	rejection, err := tool.NewInputRejection(tool.InputRejectionConfig{Message: "correct the input", Cause: errors.New("private-validator-detail")})
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := tool.NewFailure(tool.FailureConfig{Kind: tool.FailureKindFailed, Cause: rejection, Output: tool.NewTextOutput("another invocation")})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		name     string
		validate func([]byte) error
	}{
		{"panic", nil},
		{"ordinary diagnostic", func([]byte) error { return errors.New("private-validator-detail") }},
		{"independent join", func([]byte) error { return errors.Join(rejection, errors.New("private-validator-detail")) }},
		{"foreign outcome", func([]byte) error { return foreign }},
		{"panic public rejection", func([]byte) error { panic(rejection) }},
		{"cancellation diagnostic", func([]byte) error { return context.Canceled }},
	} {
		t.Run(row.name, func(t *testing.T) {
			var called atomic.Bool
			tools := concurrentToolSetTest(t, 0, inputValidatorTool{called: &called, validate: row.validate})
			manifest := tools.manifest()
			p := mustValue(manifest.propose(callResponse(requested("checked", "call")).Message, nil))
			if _, err := p.admit(t.Context(), &definition{tools: manifest}, 1); !errors.Is(err, errToolInputValidatorDefect) {
				t.Fatal("validator defect became a scheduling decision", err)
			}
			runtime := conformancetest.Runtime(t, run.Config{})
			config := Config{Tools: tools, Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
				return callResponse(requested("checked", "call")), nil
			}))}
			program := compileTest(t, runtime, config)
			result, err := startInteraction(t, runtime, program).Await(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			failure, ok := result.Termination().Failure()
			if !ok || called.Load() || strings.Contains(failure.Message(), "private-validator-detail") {
				t.Fatalf("validator defect lost its boundary: %+v called=%v", failure, called.Load())
			}
			bound := mustValue(newDispatcher(mustValue(definitionOf(program)), config))
			call := toolDispatchRequest{Call: requested("checked", "call")}
			conformancetest.CheckDispatcherRejection(t, bound, mustValue(call.effect(manifest)))
			if called.Load() {
				t.Fatal("dispatch executed a tool after its validator failed")
			}
		})
	}
}

func TestToolDefiniteFailuresRemainModelFeedbackAndNeverAdvertise(t *testing.T) {
	for _, kind := range []tool.FailureKind{tool.FailureKindFailed, tool.FailureKindRejected} {
		runtime := conformancetest.Runtime(t, run.Config{})
		calls, models := 0, 0
		tools := toolSetTest(t, scriptTool{name: "write", invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
			calls++
			return tool.Result{}, mustValue(tool.NewFailure(tool.FailureConfig{Kind: kind, Cause: errors.New("private cause"), Output: tool.NewTextOutput("public refusal")}))
		}, discover: func(tool.Output) (*chat.ToolDiscoveryResult, error) {
			t.Error("unsuccessful tool was given advertisement authority")
			return nil, nil
		}})
		program := compileTest(t, runtime, Config{Tools: tools, Model: CallModel(chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
			models++
			if models == 1 {
				return callResponse(requested("write", "call")), nil
			}
			parts := request.Messages[len(request.Messages)-1].Parts
			if len(parts) != 1 || parts[0].ToolResult == nil || !parts[0].ToolResult.IsError {
				return nil, errors.New("definite failure lost model feedback")
			}
			text, _ := parts[0].ToolResult.Output.Text()
			if text != "public refusal" {
				return nil, errors.New("diagnostic cause replaced public refusal")
			}
			return finalResponse("handled"), nil
		}))})
		if output := awaitOutput(t, startInteraction(t, runtime, program)); output.ModelResponse.Text() != "handled" || calls != 1 || models != 2 {
			t.Fatal("definite tool failure changed replay or completion semantics")
		}
	}
}

func TestToolPanicRequiresReconciliationOfTheSameDirectEffect(t *testing.T) {
	store := run.NewMemoryStore()
	runtime := conformancetest.Runtime(t, run.Config{Store: store})
	calls := 0
	program := compileTest(t, runtime, Config{Tools: toolSetTest(t, scriptTool{name: "panic", direct: true, invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
		calls++
		panic("write acknowledgement interrupted")
	}}), Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		return callResponse(requested("panic", "call")), nil
	}))})
	handle := startInteraction(t, runtime, program)
	var pending run.PendingEffect
	awaitInspection(t, runtime, handle.ID(), func(inspection run.TreeInspection) bool {
		process, _ := inspection.Process(handle.ID())
		for _, candidate := range process.PendingEffects {
			if candidate.Outcome.Status() == run.SettlementStatusUnknown {
				pending = candidate
				return true
			}
		}
		return false
	})
	projection := mustValue(DecodeToolSettlement(requested("panic", "call"), pending.Outcome))
	if _, interrupted := pending.Outcome.Interruption(); projection.Result != nil || projection.Outcome != ToolOutcomeUnknown || projection.Failure == "" || interrupted {
		t.Fatal("panic established an outcome or lost typed tool evidence")
	}
	settlement := mustValue(SettleToolResult(program, pending.Request, tool.Result{Output: tool.NewTextOutput("investigated write")}, ResultSucceeded))
	if err := handle.ResolveUnknownEffect(t.Context(), pending.Request.ID(), settlement); err != nil {
		t.Fatal(err)
	}
	output := awaitOutput(t, handle)
	if len(output.DirectToolResults) != 1 || output.DirectToolResults[0].ID != "call" || calls != 1 {
		t.Fatal("reconciliation repeated or reassigned the tool call")
	}
}

func TestEachToolCallIsDeclaredUnderItsToolsReplayPolicy(t *testing.T) {
	tools := toolSetTest(t, scriptTool{name: "read", idempotent: true}, scriptTool{name: "write"})
	definition := mustValue(newDefinition(Config{Name: "test.replay", Description: "Mix replayable and unreplayable tools.", Tools: tools}))
	for name, want := range map[string]run.ReplayPolicy{"read": run.ReplayPolicySameIdentity, "write": run.ReplayPolicyNever, "unbound": run.ReplayPolicyNever} {
		effect := mustValue(toolDispatchRequest{Call: requested(name, name)}.effect(definition.tools))
		if got := effect.Policy().Replay; got != want {
			t.Errorf("%s replay = %s; want %s", name, got, want)
		}
	}
	for _, envelope := range []effectEnvelope{{ModelCall: &modelDispatch{ModelCallIntent: ModelCallIntent{Sequence: 1}, Context: wholeContext(testInput())}}, {Preparation: &preparationDispatch{Sequence: 1, Context: wholeContext(testInput())}}} {
		if got := mustValue(envelope.effect(unrepeatable)).Policy().Replay; got != run.ReplayPolicyNever {
			t.Errorf("model operation replay = %s; want never", got)
		}
	}
}

func TestToolSetOwnsTheCapabilitiesEveryToolCallRequires(t *testing.T) {
	write := mustValue(run.ParseCapability("test.write"))
	tools := mustValue(NewToolSet(ToolSetConfig{Entries: []ToolEntry{{Tool: scriptTool{name: "write"}}}, RequiredCapabilities: mustValue(run.NewCapabilitySet(write))}))
	definition := mustValue(newDefinition(Config{Name: "test.capability", Description: "Require a grant for every tool call.", Tools: tools}))
	effect := mustValue(toolDispatchRequest{Call: requested("write", "call")}.effect(definition.tools))
	if got := effect.Policy().RequiredCapabilities.Values(); !slices.Equal(got, []run.Capability{write}) {
		t.Fatalf("tool call requires %v", got)
	}
}
