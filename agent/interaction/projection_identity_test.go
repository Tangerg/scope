package interaction

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func replaceLoggedEffect(t *testing.T, log run.Log, id run.EffectID, effect run.Effect) run.Log {
	t.Helper()
	copy := mustValue(log.Clone())
	for index, entry := range copy.Entries {
		if record, ok := entry.Record.(run.Stepped); ok {
			if record.Process != id.Process || record.Step != id.Step {
				continue
			}
			effects := record.Transition.Effects()
			effects[id.Index] = effect
			if record.Transition.Kind() == run.TransitionKindYield {
				record.Transition = mustValue(run.Yield(record.Transition.Consumed(), effects, record.Transition.Waits()...))
			} else {
				record.Transition = mustValue(run.Continue(record.Transition.Consumed(), effects...))
			}
			copy.Entries[index].Record = record
		}
	}
	if err := copy.Validate(); err != nil {
		t.Fatal("fixture changed the kernel log contract", err)
	}
	return copy
}

func replaceLoggedOutcome(t *testing.T, log run.Log, id run.EffectID, outcome run.Settlement) run.Log {
	t.Helper()
	copy := mustValue(log.Clone())
	for index, entry := range copy.Entries {
		if record, ok := entry.Record.(run.EffectSettled); ok && record.ID == id {
			record.Outcome = outcome
			copy.Entries[index].Record = record
		}
	}
	if err := copy.Validate(); err != nil {
		t.Fatal("fixture changed the kernel's settlement contract", err)
	}
	return copy
}

func requestFromIntentPrefix(t *testing.T, log run.Log, id run.EffectID) run.EffectRequest {
	t.Helper()
	for index, entry := range log.Entries {
		if step, ok := entry.Record.(run.Stepped); ok && step.Process == id.Process && step.Step == id.Step {
			log.Entries = log.Entries[:index+1]
			view := mustValue(log.Inspect())
			process, found := view.Process(id.Process)
			if found {
				for _, pending := range process.PendingEffects {
					if pending.Request.ID() == id {
						return pending.Request
					}
				}
			}
			break
		}
	}
	t.Fatal("committed intent did not produce its pending request")
	return run.EffectRequest{}
}

func TestEachProposalOwnsItsDeclaredEffectsInOrder(t *testing.T) {
	store := run.NewMemoryStore()
	runtime := conformancetest.Runtime(t, run.Config{Store: store})
	program := compileTest(t, runtime, Config{Tools: toolSetTest(t, scriptTool{name: "echo", direct: true, invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
		return tool.Result{Output: tool.NewTextOutput("done")}, nil
	}}), Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		return callResponse(requested("echo", "first"), requested("echo", "second")), nil
	}))})
	handle := startInteraction(t, runtime, program)
	awaitOutput(t, handle)
	log := mustValue(runtime.History(t.Context(), handle.ID()))
	var intents []run.EffectIntent
	for _, intent := range loggedIntents(log) {
		if _, recognized, _ := ToolCallFromEffect(intent.Effect); recognized {
			intents = append(intents, intent)
		}
	}
	if len(intents) != 2 {
		t.Fatal("fixture did not issue two distinct direct tool effects")
	}
	projection := mustValue(NewHistoryProjection(program))
	round := mustValue(projection.SettledResults(log))[0]
	for index, intent := range intents {
		if ref, ok := round.Reference(uint32(index)); !ok || ref != intent.ID {
			t.Fatal("call did not own its declared effect", index, ref)
		}
	}

	t.Run("swapped declarations", func(t *testing.T) {
		swapped := replaceLoggedEffect(t, log, intents[0].ID, intents[1].Effect)
		swapped = replaceLoggedEffect(t, swapped, intents[1].ID, intents[0].Effect)
		assertProjectionRejection(t, program, swapped)
	})
	t.Run("different replay policy", func(t *testing.T) {
		policy := intents[0].Effect.Policy()
		if policy.Replay == run.ReplayPolicyNever {
			policy.Replay = run.ReplayPolicySameIdentity
		} else {
			policy.Replay = run.ReplayPolicyNever
		}
		changed := mustValue(run.NewDispatcherEffect(intents[0].Effect.Payload(), policy))
		assertProjectionRejection(t, program, replaceLoggedEffect(t, log, intents[0].ID, changed))
	})
	question := mustValue(newInputRequest([]byte(`"Approve?"`), []byte(`{"type":"boolean"}`), []byte(`null`)))
	for _, resume := range []*toolResume{nil, {Reference: intents[0].ID, InputRequest: question, InputResponse: []byte(`true`)}} {
		changed := mustValue(toolDispatchRequest{Call: requested("echo", "first"), Resume: resume}.effect(toolManifest{}))
		corrupt := replaceLoggedEffect(t, log, intents[1].ID, changed)
		assertProjectionRejection(t, program, corrupt)
	}
}

func TestContinuationProjectionRequiresTheExactOutstandingQuestion(t *testing.T) {
	store := run.NewMemoryStore()
	runtime := conformancetest.Runtime(t, run.Config{Store: store})
	question := mustValue(newInputRequest([]byte(`"Approve?"`), []byte(`{"type":"boolean"}`), []byte(`{"checkpoint":1}`)))
	program := compileTest(t, runtime, Config{Tools: toolSetTest(t, scriptTool{name: "ask", direct: true, invoke: func(_ context.Context, invocation tool.Invocation) (tool.Result, error) {
		if _, resumed := invocation.Continuation(); !resumed {
			return tool.Result{InputRequest: &question}, nil
		}
		return tool.Result{Output: tool.NewTextOutput("confirmed")}, nil
	}}), Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		return callResponse(requested("ask", "approval")), nil
	}))})
	handle := startInteraction(t, runtime, program)
	var pending PendingToolInput
	awaitInspection(t, runtime, handle.ID(), func(view run.TreeInspection) bool {
		inputs := PendingToolInputs(program, view)
		if len(inputs) == 1 {
			pending = inputs[0]
			return true
		}
		return false
	})
	if err := handle.Answer(t.Context(), pending.WaitKey(), true); err != nil {
		t.Fatal(err)
	}
	awaitOutput(t, handle)
	log := mustValue(runtime.History(t.Context(), handle.ID()))
	var intent run.EffectIntent
	for _, candidate := range loggedIntents(log) {
		if candidate.Effect.Target() == run.EffectTargetDispatcher {
			envelope := mustValue(decodeEffect(candidate.Effect.Payload()))
			if envelope.ToolCall != nil && envelope.ToolCall.Resume != nil {
				intent = candidate
			}
		}
	}
	if !intent.ID.Valid() {
		t.Fatal("fixture did not emit a continuation")
	}
	rounds := mustValue(mustValue(NewHistoryProjection(program)).SettledResults(log))
	if len(rounds) != 1 || !rounds[0].Complete() {
		t.Fatal("the admitted answer did not complete the call")
	}
	t.Run("different schema-valid answer", func(t *testing.T) {
		envelope := mustValue(decodeEffect(intent.Effect.Payload()))
		envelope.ToolCall.Resume.InputResponse = []byte(`false`)
		effect := mustValue(run.NewDispatcherEffect(mustValue(run.EncodePayload(envelope)), intent.Effect.Policy()))
		assertProjectionRejection(t, program, replaceLoggedEffect(t, log, intent.ID, effect))
	})
	t.Run("delivered but unconsumed answer", func(t *testing.T) {
		prefix := mustValue(log.Clone())
		for index, entry := range prefix.Entries {
			step, ok := entry.Record.(run.Stepped)
			if !ok || step.Process != intent.ID.Process || step.Step != intent.ID.Step {
				continue
			}
			step.Transition = mustValue(run.Yield(0, step.Transition.Effects(), step.Transition.Waits()...))
			prefix.Entries[index].Record = step
			prefix.Entries = prefix.Entries[:index+1]
			break
		}
		if err := prefix.Validate(); err != nil {
			t.Fatal("fixture changed the kernel log contract", err)
		}
		assertProjectionRejection(t, program, prefix)
	})
	for _, change := range []func(*toolDispatchRequest){
		func(request *toolDispatchRequest) { request.Call.ID = "another-provider-call" },
		func(request *toolDispatchRequest) {
			request.Resume.InputRequest = mustValue(newInputRequest([]byte(`"Changed question?"`), question.ResponseSchema().JSON(), question.State()))
		},
		func(request *toolDispatchRequest) {
			request.Resume.InputRequest = mustValue(newInputRequest(question.Prompt(), question.ResponseSchema().JSON(), []byte(`{"checkpoint":2}`)))
		},
		func(request *toolDispatchRequest) { request.Resume.Reference = intent.ID },
	} {
		envelope := mustValue(decodeEffect(intent.Effect.Payload()))
		change(envelope.ToolCall)
		effect := mustValue(run.NewDispatcherEffect(mustValue(run.EncodePayload(envelope)), unrepeatable))
		assertProjectionRejection(t, program, replaceLoggedEffect(t, log, intent.ID, effect))
	}
}

func TestDelegateIntentProjectionRequiresTheExactDeclaredBinding(t *testing.T) {
	store := run.NewMemoryStore()
	runtime := conformancetest.Runtime(t, run.Config{Store: store, ProcessAdmitter: run.ProcessAdmitterFunc(func(ctx context.Context, admission run.ProcessAdmission) error {
		if admission.ProcessID().Depth() > 0 {
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	})})
	delegate := compiledDelegate(t, runtime.Compiler(), "worker", func(value delegateValue) (delegateValue, error) { return value, nil })
	foreign := compiledDelegate(t, runtime.Compiler(), "foreign", func(value delegateValue) (delegateValue, error) { return value, nil })
	proposal := chat.ToolCall{ID: "delegation", Name: "worker", Arguments: `{"value":3}`}
	program := compileTest(t, runtime, Config{Delegates: []Delegate{delegate}, Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		return callResponse(proposal), nil
	}))})
	handle := startInteraction(t, runtime, program)
	var intent run.EffectIntent
	log := awaitLog(t, runtime, handle.ID(), func(log run.Log) bool {
		for _, candidate := range loggedIntents(log) {
			if candidate.Effect.Target() == run.EffectTargetFramework {
				intent = candidate
				return true
			}
		}
		return false
	})
	for _, row := range []struct {
		name   string
		change func(*run.ChildSpec)
	}{
		{"child key", func(spec *run.ChildSpec) { spec.Key = mustValue(run.ParseChildKey("undeclared")) }},
		{"program", func(spec *run.ChildSpec) { spec.ProgramRef = foreign.child.Program.ProgramRef() }},
		{"input", func(spec *run.ChildSpec) { spec.Input = mustValue(run.EncodePayload(delegateValue{Value: 4})) }},
		{"budget", func(spec *run.ChildSpec) { spec.Budget.Steps = run.NewQuota(1) }},
		{"capabilities", func(spec *run.ChildSpec) {
			spec.Capabilities = mustValue(run.NewCapabilitySet(mustValue(run.ParseCapability("foreign.write"))))
		}},
	} {
		t.Run(row.name, func(t *testing.T) {
			spec := childStart(t, intent.Effect)
			row.change(&spec)
			changed := replaceLoggedEffect(t, log, intent.ID, mustValue(run.NewChildStartEffect(spec)))
			assertProjectionRejection(t, program, changed)
		})
	}
	spec := childStart(t, intent.Effect)
	child := mustValue(handle.ID().Child(spec.Key))
	control := mustValue(run.NewChildCancelEffect(child, "not a delegated start"))
	assertProjectionRejection(t, program, replaceLoggedEffect(t, log, intent.ID, control))
	ordinary := mustValue(toolDispatchRequest{Call: proposal}.effect(toolManifest{}))
	assertProjectionRejection(t, program, replaceLoggedEffect(t, log, intent.ID, ordinary))
}

func TestDelegateResultProjectionRequiresTheDeclaredOutputContract(t *testing.T) {
	store := run.NewMemoryStore()
	runtime := conformancetest.Runtime(t, run.Config{Store: store, CheckpointInterval: 1000})
	delegate := compiledDelegate(t, runtime.Compiler(), "worker", func(value delegateValue) (delegateValue, error) { return value, nil })
	models := 0
	program := compileTest(t, runtime, Config{Delegates: []Delegate{delegate}, Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		models++
		if models == 1 {
			return callResponse(chat.ToolCall{ID: "delegation", Name: "worker", Arguments: `{"value":3}`}), nil
		}
		return finalResponse("done"), nil
	}))})
	handle := startInteraction(t, runtime, program)
	awaitOutput(t, handle)
	log := mustValue(runtime.History(t.Context(), handle.ID()))
	if rounds := mustValue(mustValue(NewHistoryProjection(program)).SettledResults(log)); len(rounds) != 1 || !rounds[0].Complete() {
		t.Fatal("valid delegated output was not projected")
	}
	corrupt := mustValue(log.Clone())
	output := mustValue(run.EncodePayload("wrong output type"))
	termination := mustValue(mustValue(run.ParsePayload([]byte(`{"output":"wrong output type"}`))).Decode[run.Termination]())
	for index, entry := range corrupt.Entries {
		switch record := entry.Record.(type) {
		case run.Stepped:
			if record.Process.Depth() > 0 && record.Transition.Kind() == run.TransitionKindComplete {
				record.Transition = mustValue(run.Complete(record.Transition.Consumed(), output))
				corrupt.Entries[index].Record = record
			}
		case run.Exited:
			if record.Process.Depth() > 0 {
				record.Termination = termination
				corrupt.Entries[index].Record = record
			}
		}
	}
	if err := corrupt.Validate(); err != nil {
		t.Fatal("fixture changed the kernel's lifecycle contract", err)
	}
	assertProjectionRejection(t, program, corrupt)
}

func TestToolProjectionRequiresTheExactProposalAndOutcomeVariant(t *testing.T) {
	store := run.NewMemoryStore()
	runtime := conformancetest.Runtime(t, run.Config{Store: store, CheckpointInterval: 1000})
	program := compileTest(t, runtime, Config{Revision: "preparer", ContextPreparer: contextPreparerFunc(func(_ context.Context, invocation ContextInvocation) (PreparedContext, error) {
		request := invocation.Request()
		return PreparedContext{Messages: request.Messages}, nil
	}), Tools: toolSetTest(t, scriptTool{name: "echo", direct: true, invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
		return tool.Result{Output: tool.NewTextOutput("done")}, nil
	}}), Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		return callResponse(requested("echo", "call")), nil
	}))})
	handle := startInteraction(t, runtime, program)
	awaitOutput(t, handle)
	log := mustValue(runtime.History(t.Context(), handle.ID()))
	var model, invocation run.EffectIntent
	for _, intent := range loggedIntents(log) {
		if _, isTool, _ := ToolCallFromEffect(intent.Effect); isTool {
			invocation = intent
		} else if _, isModel, _ := ModelCallFromEffect(intent.Effect); isModel {
			model = intent
		}
	}
	for _, row := range []struct {
		call            chat.ToolCall
		recoveryAllowed bool
	}{
		{requested("echo", "unproposed"), true},
		{requested("foreign", "call"), false},
		{chat.ToolCall{ID: "call", Name: "echo", Arguments: `{"changed":true}`}, false},
	} {
		effect := mustValue(toolDispatchRequest{Call: row.call}.effect(toolManifest{}))
		changed := replaceLoggedEffect(t, log, invocation.ID, effect)
		assertProjectionRejection(t, program, changed)
		request := requestFromIntentPrefix(t, changed, invocation.ID)
		settlement, err := SettleToolResult(program, request, tool.Result{}, ResultSucceeded)
		if row.recoveryAllowed {
			if err != nil || !settlement.Valid() {
				t.Fatal("captured valid tool contract rejected an investigated result", err)
			}
		} else if !errors.Is(err, ErrInvalidProtocol) || settlement.Valid() {
			t.Fatal("investigated result bypassed the captured tool contract", err)
		}
	}
	malformed := mustValue(run.NewDispatcherEffect(mustValue(run.ParsePayload([]byte(`{"unknown_operation":true}`))), unrepeatable))
	malformedLog := replaceLoggedEffect(t, log, invocation.ID, malformed)
	assertProjectionRejection(t, program, malformedLog)
	malformedRequest := requestFromIntentPrefix(t, malformedLog, invocation.ID)
	if _, err := ToolInvocationFromRequest(run.EffectRequest{}); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatal("tool invocation fabricated a missing request", err)
	}
	if _, err := ToolInvocationFromRequest(malformedRequest); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatal("malformed persisted intent acquired tool attribution", err)
	}
	if _, err := SettleModelResult(program, malformedRequest, finalResponse("replacement")); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatal("malformed persisted intent acquired model recovery authority", err)
	}
	if _, err := SettlePreparedContext(program, malformedRequest, PreparedContext{Messages: testInput().Messages}); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatal("malformed intent acquired context recovery authority", err)
	}
	modelRequest := requestFromIntentPrefix(t, log, model.ID)
	if _, err := SettlePreparedContext(program, modelRequest, PreparedContext{Messages: testInput().Messages}); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatal("model request acquired context recovery authority", err)
	}
	if _, err := SettleToolResult(program, modelRequest, tool.Result{}, ResultSucceeded); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatal("model request acquired tool recovery authority", err)
	}
	beforeProposal := mustValue(toolDispatchRequest{Call: requested("echo", "call")}.effect(toolManifest{}))
	assertProjectionRejection(t, program, replaceLoggedEffect(t, log, model.ID, beforeProposal))
	for _, wire := range []string{
		`{}`,
		`{"tool_result":{"completion":{"disposition":"succeeded","output":{"content":[{"kind":"invalid"}]}}}}`,
		`{"prepared_context":{"messages":[{"role":"user","parts":[{"kind":"text","text":"wrong operation"}]}]}}`,
	} {
		outcome := mustValue(run.NewSettlement(run.SettlementStatusSucceeded, mustValue(run.ParsePayload([]byte(wire)))))
		assertProjectionRejection(t, program, replaceLoggedOutcome(t, log, invocation.ID, outcome))
	}
	// The encoder rejects duplicate call IDs, so the log is forged at the wire.
	distinct := mustValue((modelCallResult{Response: callResponse(requested("echo", "same"), requested("echo", "other"))}).settlement())
	forged := bytes.ReplaceAll(distinct.Payload().JSON(), []byte(`"other"`), []byte(`"same"`))
	duplicate := mustValue(run.NewSettlement(run.SettlementStatusSucceeded, mustValue(run.ParsePayload(forged))))
	assertProjectionRejection(t, program, replaceLoggedOutcome(t, log, model.ID, duplicate))
}

func TestOnlyAnAdmittedModelProposalCanAcquireAnEffect(t *testing.T) {
	program, history := toolRoundHistory(t, 1)
	var model, toolCall run.EffectIntent
	for _, intent := range loggedIntents(history) {
		dispatch := mustValue(decodeEffect(intent.Effect.Payload()))
		if model.ID.Valid() && dispatch.ToolCall != nil {
			toolCall = intent
			break
		}
		if dispatch.ModelCall != nil {
			model = intent
		}
	}
	call := mustValue(decodeEffect(toolCall.Effect.Payload())).ToolCall.Call
	for _, scenario := range []string{"truncated", "invalid sibling arguments", "absent from model request"} {
		t.Run(scenario, func(t *testing.T) {
			log := history
			switch scenario {
			case "absent from model request":
				source := mustValue(decodeEffect(model.Effect.Payload()))
				source.ModelCall.Tools = nil
				effect := mustValue(run.NewDispatcherEffect(mustValue(run.EncodePayload(source)), model.Effect.Policy()))
				log = replaceLoggedEffect(t, log, model.ID, effect)
			default:
				response := callResponse(call)
				if scenario == "truncated" {
					response.Output.FinishReason = chat.FinishReasonLength
				} else {
					response = callResponse(call, chat.ToolCall{ID: "invalid-sibling", Name: call.Name, Arguments: `{"unexpected":true}`})
				}
				log = replaceLoggedOutcome(t, log, model.ID, mustValue((modelCallResult{Response: response}).settlement()))
			}
			for index, entry := range log.Entries {
				step, ok := entry.Record.(run.Stepped)
				if ok && step.Process == toolCall.ID.Process && step.Step == toolCall.ID.Step {
					prefix := run.Log{Root: log.Root, Entries: log.Entries[:index]}
					rounds, err := mustValue(NewHistoryProjection(program)).SettledResults(prefix)
					if err != nil || len(rounds) != 0 {
						t.Fatalf("a proposal without an external call corrupted the history: %v %v", rounds, err)
					}
					break
				}
			}
			assertProjectionRejection(t, program, log)
		})
	}
}
