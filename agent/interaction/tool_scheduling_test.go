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

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/jsonschema"
)

func startedCall(t testing.TB, calls []chat.ToolCall, id run.EffectID, effect run.Effect) (int, run.Message) {
	t.Helper()
	if spec, delegated := effect.ChildStart(); delegated {
		index := slices.IndexFunc(calls, func(call chat.ToolCall) bool { return must(DelegateChildKey(1, call)) == spec.Key })
		refusal := run.NewFailureClassification(run.FailureKindContract, "test.child.rejected").Failure("refused")
		return index, run.StartRejection{Child: must(id.Process.Child(spec.Key)), Failure: refusal}
	}
	dispatch := must(decodeEffect(effect.Payload())).ToolCall
	if dispatch == nil {
		t.Fatal("the round ended before every call did")
	}
	result := succeededCallResult(tool.NewTextOutput("done"))
	return slices.Index(calls, dispatch.Call), run.Completion{Effect: id, Outcome: must((toolDispatchResult{Completion: &result}).settlement())}
}

func TestEachCallStartsOnceItMayOverlapEveryEarlierActiveCall(t *testing.T) {
	delegate := compiledDelegate(t, conformancetest.Build, "worker", func(value delegateValue) (delegateValue, error) { return value, nil })
	sharing := func(resource string, concurrent bool) func(tool.Invocation) (string, bool) {
		return func(tool.Invocation) (string, bool) { return resource, concurrent }
	}
	entries := []ToolEntry{
		{Tool: scriptTool{name: "undeclared"}},
		{Tool: scriptTool{name: "exclusive", classify: sharing("", false)}},
		{Tool: scriptTool{name: "free", classify: sharing("", true)}},
		{Tool: scriptTool{name: "disk", classify: sharing("disk", true)}},
		{Tool: scriptTool{name: "screen", classify: sharing("screen", true)}},
		{Delegate: delegate},
	}
	for _, row := range []struct {
		name      string
		calls     string
		tools     int
		delegates run.Quota
		finish    []int
		starts    [][]int
	}{
		{"an undeclared tool executes alone", "free undeclared free", 3, run.Quota{}, []int{0, 1}, [][]int{{0}, {1}, {2}}},
		{"an exclusive call executes alone", "exclusive free free", 3, run.Quota{}, []int{0, 1}, [][]int{{0}, {1, 2}, nil}},
		{"concurrent calls fill their limit", "free free free", 2, run.Quota{}, []int{1, 0}, [][]int{{0, 1}, {2}, nil}},
		{"a resource delays only a call that shares it", "disk screen disk", 3, run.Quota{}, []int{0, 1}, [][]int{{0, 1}, {2}, nil}},
		{"no call starts before an earlier one", "disk disk screen", 3, run.Quota{}, []int{0, 1}, [][]int{{0}, {1, 2}, nil}},
		{"delegates overlap concurrent tools", "worker free worker disk", 2, run.Quota{}, []int{3, 0}, [][]int{{0, 1, 2, 3}, nil, nil}},
		{"an exclusive tool waits for delegates and holds them back", "worker worker undeclared worker", 3, run.Quota{}, []int{1, 0, 2}, [][]int{{0, 1}, nil, {2}, {3}}},
		{"delegates do not use the tool limit", "free worker worker free", 1, run.Quota{}, []int{1, 0}, [][]int{{0, 1, 2}, nil, {3}}},
		{"tools do not use the delegate limit", "worker free free worker", 2, run.NewQuota(1), []int{1, 0}, [][]int{{0, 1, 2}, nil, {3}}},
	} {
		t.Run(row.name, func(t *testing.T) {
			var calls []chat.ToolCall
			for index, name := range strings.Fields(row.calls) {
				call := requested(name, strconv.Itoa(index))
				if name == "worker" {
					call.Arguments = `{"value":1}`
				}
				calls = append(calls, call)
			}
			tools := must(NewToolSet(ToolSetConfig{Revision: "test-tools", Entries: entries, MaxConcurrentCalls: row.tools, MaxConcurrentDelegates: row.delegates}))
			d := must(newDefinition(Config{Name: "test.schedule", Description: "Start calls as they may overlap.", Tools: tools}))
			current := must(d.Start(testPayload()))
			advance(t, current, 1)
			var answer run.Message = run.Completion{Effect: testTurn(1).EffectID(0), Outcome: must((resultEnvelope{ModelResult: callResponse(calls...)}).settlement())}
			endings := make(map[int]run.Message, len(calls))
			for index, want := range row.starts {
				turn := testTurn(uint64(index + 2))
				var started []int
				for position, effect := range advance(t, current, turn.Step, answer).Effects() {
					call, ending := startedCall(t, calls, turn.EffectID(uint32(position)), effect)
					started, endings[call] = append(started, call), ending
				}
				if !slices.Equal(started, want) {
					t.Fatalf("Step %d started calls %v, want %v", turn.Step, started, want)
				}
				if index == len(row.finish) {
					break
				}
				var outstanding []run.EffectPosition
				for _, ending := range endings {
					if completion, dispatched := ending.(run.Completion); dispatched {
						outstanding = append(outstanding, completion.Effect.Position())
					}
				}
				current = must(d.Restore(t.Context(), statePoint(must(current.Snapshot()), outstanding...)))
				finished := row.finish[index]
				answer = endings[finished]
				delete(endings, finished)
			}
		})
	}
}

func TestACallAwaitingInputStillCountsTowardTheLimit(t *testing.T) {
	tools := concurrentToolSetTest(t, 1, scriptTool{name: "echo", classify: func(tool.Invocation) (string, bool) { return "", true }})
	d := must(newDefinition(Config{Name: "test.schedule", Description: "Hold a call back.", Tools: tools}))
	current := must(d.Start(testPayload()))
	advance(t, current, 1)
	response := callResponse(requested("echo", "asking"), requested("echo", "held"))
	advance(t, current, 2, run.Completion{Effect: testTurn(1).EffectID(0), Outcome: must((resultEnvelope{ModelResult: response}).settlement())})
	question := must(newInputRequest([]byte(`"Approve?"`), []byte(`{"type":"boolean"}`), []byte(`null`)))
	asked := advance(t, current, 3, run.Completion{Effect: testTurn(2).EffectID(0), Outcome: must((toolDispatchResult{InputRequest: &question}).settlement())})
	if asked.EffectCount() != 0 || len(asked.Waits()) != 1 {
		t.Fatalf("a question started %d calls and opened %d waits", asked.EffectCount(), len(asked.Waits()))
	}
}

func TestProposalClassifiesEveryCallBeforeAnyStarts(t *testing.T) {
	manifest := concurrentToolSetTest(t, 0, scriptTool{name: "echo", classify: func(input tool.Invocation) (string, bool) {
		if requestedCall(input) == "last" {
			panic("classifier defect")
		}
		return "", false
	}}).manifest()
	p := must(manifest.propose(callResponse(requested("echo", "first"), requested("echo", "last")).Message, nil))
	if _, err := p.admit(t.Context(), manifest, 1); err == nil || !strings.Contains(err.Error(), "classifier defect") {
		t.Fatal("a later classifier panic did not stop the proposal", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.admit(ctx, manifest, 1); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled admission continued", err)
	}
}

func TestMixedRoundRunsDelegatesBesideConcurrentTools(t *testing.T) {
	for _, concurrent := range []bool{false, true} {
		t.Run(strconv.FormatBool(concurrent), func(t *testing.T) {
			store := run.NewMemoryStore()
			runtime := conformancetest.Runtime(t, run.Config{Store: store, CheckpointInterval: 1})
			delegate := compiledDelegate(t, runtime.Build(), "worker", func(input delegateValue) (delegateValue, error) { return input, nil })
			echo := scriptTool{name: "echo", invoke: func(_ context.Context, input tool.Invocation) (tool.Result, error) {
				return tool.Result{Output: tool.NewTextOutput(requestedCall(input))}, nil
			}}
			offered := ToolSetConfig{Entries: []ToolEntry{{Delegate: delegate}, {Tool: echo}}}
			if concurrent {
				echo.classify = func(tool.Invocation) (string, bool) { return "", true }
				offered.Entries[1].Tool, offered.Revision = echo, "test-tools"
			}
			calls := []chat.ToolCall{
				{ID: "first", Name: "worker", Arguments: `{"value":1}`},
				{ID: "second", Name: "worker", Arguments: `{"value":2}`},
				requested("echo", "ordinary"),
				{ID: "last", Name: "worker", Arguments: `{"value":3}`},
			}
			modelCalls := 0
			program := compileTest(t, runtime, Config{Tools: must(NewToolSet(offered)), Model: CallModel(chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
				if len(request.Tools) != 2 || request.Tools[0].Name != "worker" || request.Tools[1].Name != "echo" {
					return nil, errors.New("the model did not read the entries in their declared order")
				}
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
			log := must(runtime.History(t.Context(), handle.ID()))
			if err := runtime.VerifyRecovery(t.Context(), program, log); err != nil {
				t.Fatal("a mixed round cannot be recovered", err)
			}
			for _, entry := range log.Entries {
				if step, ok := entry.Record.(run.Stepped); ok && step.Transition.Kind() == run.TransitionKindContinue {
					t.Fatalf("Step %d spent a commit without declaring the next operation", step.Step)
				}
			}
			rounds := must(ProjectHistory(log, program.Ref())).SettledResults()
			if len(rounds) != 1 || !rounds[0].Complete() || rounds[0].CallCount() != uint32(len(calls)) {
				t.Fatal("mixed round did not complete all four calls")
			}
			steps := make([]uint64, len(calls))
			for i, entry := range rounds[0].Entries() {
				if entry.Call != calls[i] || entry.ToolCallIndex != uint32(i) || entry.Disposition != ResultSucceeded {
					t.Fatalf("entry %d lost its call or result: %+v", i, entry)
				}
				steps[i] = entry.Reference.Step - rounds[0].Entries()[0].Reference.Step
			}
			overlapped := steps[1] == 0 && steps[2] == 0 && steps[3] == 0
			serialized := steps[1] == 0 && steps[2] > 0 && steps[3] > steps[2]
			if overlapped != concurrent || serialized == concurrent {
				t.Fatalf("calls started %v Steps after the first", steps)
			}
		})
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
	rounds := must(ProjectHistory(log, program.Ref())).SettledResults()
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
			for _, intent := range loggedIntents(must(runtime.History(t.Context(), handle.ID()))) {
				if _, isTool := must(DecodeDispatchIntent(intent.Effect)).(ToolCallIntent); isTool {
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
			p := must(manifest.propose(callResponse(requested("checked", "call")).Message, nil))
			if _, err := p.admit(t.Context(), manifest, 1); !errors.Is(err, errToolInputValidatorDefect) {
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
			bound := must(newDispatcher(must(definitionOf(program)), config))
			call := toolDispatch{Call: requested("checked", "call")}
			conformancetest.CheckDispatcherRejection(t, bound, must(call.effect(manifest)))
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
			return tool.Result{}, must(tool.NewFailure(tool.FailureConfig{Kind: kind, Cause: errors.New("private cause"), Output: tool.NewTextOutput("public refusal")}))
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
	projection := must(DecodeToolSettlement(requested("panic", "call"), pending.Outcome))
	if projection.Result != nil || projection.Evidence != nil || projection.Outcome != ToolOutcomeUnknown || projection.Diagnostic == "" {
		t.Fatal("panic established an outcome or evidence of one")
	}
	settlement := must(SettleToolResult(program, pending.Request, tool.Result{Output: tool.NewTextOutput("investigated write")}, ResultSucceeded))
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
	definition := must(newDefinition(Config{Name: "test.replay", Description: "Mix replayable and unreplayable tools.", Tools: tools}))
	for name, want := range map[string]run.ReplayPolicy{"read": run.ReplayPolicySameIdentity, "write": run.ReplayPolicyNever, "unbound": run.ReplayPolicyNever} {
		effect := must(toolDispatch{Call: requested(name, name)}.effect(definition.tools))
		if got := effect.Policy().Replay; got != want {
			t.Errorf("%s replay = %s; want %s", name, got, want)
		}
	}
	for _, envelope := range []effectEnvelope{{ModelCall: &modelDispatch{ModelCallIntent: ModelCallIntent{Sequence: 1}, Context: wholeContext(testInput())}}, {Preparation: &preparationDispatch{Sequence: 1, Context: wholeContext(testInput())}}} {
		if got := must(envelope.effect(unrepeatable)).Policy().Replay; got != run.ReplayPolicyNever {
			t.Errorf("model operation replay = %s; want never", got)
		}
	}
}

func TestToolSetOwnsTheCapabilitiesEveryToolCallRequires(t *testing.T) {
	write := must(run.ParseCapability("test.write"))
	tools := must(NewToolSet(ToolSetConfig{Entries: []ToolEntry{{Tool: scriptTool{name: "write"}}}, RequiredCapabilities: must(run.NewCapabilitySet(write))}))
	definition := must(newDefinition(Config{Name: "test.capability", Description: "Require a grant for every tool call.", Tools: tools}))
	effect := must(toolDispatch{Call: requested("write", "call")}.effect(definition.tools))
	if got := effect.Policy().RequiredCapabilities.Values(); !slices.Equal(got, []run.Capability{write}) {
		t.Fatalf("tool call requires %v", got)
	}
}
