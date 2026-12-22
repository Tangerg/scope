package operation_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/operation"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
	"github.com/Tangerg/scope/core/invocation"
)

func require[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func compile[I, O any](runtime *run.Runtime, safety operation.Safety, perform operation.Func[I, O]) run.Program[I, O] {
	return require(operation.Compile(runtime.Compiler(), operation.Config[I, O]{
		Name: "test.call", Description: "Make one external call.", Perform: perform, Safety: safety,
	}))
}

func start[I, O any](t *testing.T, runtime *run.Runtime, program run.Program[I, O], input I) *run.Handle[O] {
	t.Helper()
	return require(runtime.Start(t.Context(), program, run.StartRequest[I]{ID: run.StartID{Scope: "operation", Key: "call"}, Input: input}))
}

// pendingUnknown waits for the tree to go idle and reports its only Unknown.
func pendingUnknown(t *testing.T, runtime *run.Runtime, root run.ProcessID) (run.EffectID, bool) {
	t.Helper()
	synctest.Wait()
	process, _ := require(runtime.Inspect(t.Context(), root)).Process(root)
	for _, pending := range process.PendingEffects {
		if pending.Outcome.Status() == run.SettlementStatusUnknown {
			return pending.Request.ID(), true
		}
	}
	return run.EffectID{}, false
}

func TestCallReceivesItsInputAndCompletesTheProcess(t *testing.T) {
	runtime := conformancetest.Runtime(t, run.Config{})
	var identity run.EffectID
	program := compile(runtime, operation.AtMostOnce, func(_ context.Context, request operation.Request[[]int]) (int, error) {
		identity = request.EffectID
		return len(request.Input), nil
	})
	handle := start(t, runtime, program, []int{7, 8})
	if output := require(require(handle.Await(t.Context())).Output()); output != 2 {
		t.Fatalf("output = %d", output)
	}
	if identity != (run.EffectID{Process: handle.ID(), Step: 1}) {
		t.Fatalf("call identity = %v", identity)
	}
}

func TestBudgetIsExactlyWhatOneCallConsumes(t *testing.T) {
	exact := operation.Budget()
	for name, sample := range map[string]struct {
		budget run.Budget
		status run.Status
	}{
		"exact":       {exact, run.StatusCompleted},
		"no steps":    {run.Budget{Steps: run.NewQuota(1), Effects: exact.Effects, Messages: exact.Messages}, run.StatusFailed},
		"no effects":  {run.Budget{Steps: exact.Steps, Effects: run.NewQuota(0), Messages: exact.Messages}, run.StatusFailed},
		"no messages": {run.Budget{Steps: exact.Steps, Effects: exact.Effects, Messages: run.NewQuota(0)}, run.StatusFailed},
	} {
		t.Run(name, func(t *testing.T) {
			runtime := conformancetest.Runtime(t, run.Config{Budget: sample.budget})
			program := compile(runtime, operation.AtMostOnce, func(_ context.Context, request operation.Request[string]) (string, error) {
				return request.Input, nil
			})
			if status := require(start(t, runtime, program, "work").Await(t.Context())).Termination().Status(); status != sample.status {
				t.Fatalf("status = %s, want %s", status, sample.status)
			}
		})
	}
}

func TestSafetyDecidesWhatAnErrorProves(t *testing.T) {
	cause := errors.New("connection reset")
	failed := &invocation.Failure{Kind: invocation.FailureFailed, Cause: cause}
	declined := &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: cause}
	for _, test := range []struct {
		name   string
		safety operation.Safety
		err    error
		code   string // empty when the outcome stays Unknown
	}{
		{"at most once", operation.AtMostOnce, cause, ""},
		{"idempotent", operation.Idempotent, cause, ""},
		{"read only", operation.ReadOnly, cause, "operation.failed"},
		{"at most once, definite failure", operation.AtMostOnce, failed, "operation.failed"},
		{"idempotent, never executed", operation.Idempotent, fmt.Errorf("adapter: %w", declined), "operation.not_executed"},
		{"read only, never executed", operation.ReadOnly, declined, "operation.not_executed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				runtime := conformancetest.Runtime(t, run.Config{})
				handle := start(t, runtime, compile(runtime, test.safety, func(context.Context, operation.Request[int]) (int, error) { return 0, test.err }), 1)
				if _, unknown := pendingUnknown(t, runtime, handle.ID()); unknown != (test.code == "") {
					t.Fatalf("unknown = %t", unknown)
				}
				if test.code == "" {
					return
				}
				failure, present := require(handle.Await(t.Context())).Termination().Failure()
				if !present || failure.Kind() != run.FailureKindExternal || failure.Code() != test.code {
					t.Fatalf("failure = %v", failure)
				}
			})
		})
	}
}

func TestOnlyARepeatableCallReplaysUnderItsIdentity(t *testing.T) {
	for _, safety := range []operation.Safety{operation.AtMostOnce, operation.Idempotent} {
		synctest.Test(t, func(t *testing.T) {
			runtime := conformancetest.Runtime(t, run.Config{})
			var attempts []operation.Request[string]
			handle := start(t, runtime, compile(runtime, safety, func(_ context.Context, request operation.Request[string]) (string, error) {
				attempts = append(attempts, request)
				if len(attempts) == 1 {
					return "", errors.New("acknowledgment lost")
				}
				return "accepted", nil
			}), "order")
			effect, _ := pendingUnknown(t, runtime, handle.ID())
			err := handle.ReplayUnknownEffect(t.Context(), effect)
			if safety == operation.AtMostOnce {
				if !errors.Is(err, run.ErrEffectReplayForbidden) || len(attempts) != 1 {
					t.Fatalf("an unrepeatable call ran %d times: %v", len(attempts), err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if output := require(require(handle.Await(t.Context())).Output()); output != "accepted" {
				t.Fatalf("output = %q", output)
			}
			if len(attempts) != 2 || attempts[0] != attempts[1] {
				t.Fatalf("replay changed the request: %+v", attempts)
			}
		})
	}
}

type level string

func (level) JSONSchemaEnum() []string { return []string{"low", "high"} }

func TestOutputContractHoldsForCallsAndHostResolutions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runtime := conformancetest.Runtime(t, run.Config{})
		handle := start(t, runtime, compile(runtime, operation.AtMostOnce, func(context.Context, operation.Request[int]) (level, error) {
			return "undeclared", nil
		}), 1)
		effect, unknown := pendingUnknown(t, runtime, handle.ID())
		if !unknown {
			t.Fatal("an executed call with an invalid output became a definite outcome")
		}
		resolve := func(value string) error {
			return handle.ResolveUnknownEffect(t.Context(), effect, require(run.NewSettlement(run.SettlementStatusSucceeded, require(run.EncodePayload(value)))))
		}
		if err := resolve("undeclared"); !errors.Is(err, run.ErrInvalidPayload) {
			t.Fatalf("resolution outside the output schema: %v", err)
		}
		if err := resolve("high"); err != nil {
			t.Fatal(err)
		}
		if output := require(require(handle.Await(t.Context())).Output()); output != "high" {
			t.Fatalf("output = %q", output)
		}
	})
}

func TestStoppedWriterSettlesOnlyWhatTheCallEstablished(t *testing.T) {
	denied := errors.New("access denied")
	for _, test := range []struct {
		name     string
		result   func(context.Context) (string, error)
		repeated bool
		failed   bool
	}{
		{"context error", func(ctx context.Context) (string, error) { return "", fmt.Errorf("read: %w", ctx.Err()) }, true, false},
		{"context cause", func(ctx context.Context) (string, error) { return "", fmt.Errorf("read: %w", context.Cause(ctx)) }, true, false},
		{"claimed failure", func(ctx context.Context) (string, error) {
			return "", &invocation.Failure{Kind: invocation.FailureFailed, Cause: ctx.Err()}
		}, true, false},
		{"unrelated error", func(context.Context) (string, error) { return "", denied }, false, true},
		{"finished read", func(context.Context) (string, error) { return "value", nil }, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var attempts []run.EffectID
				read := func(ctx context.Context, request operation.Request[int]) (string, error) {
					attempts = append(attempts, request.EffectID)
					if len(attempts) > 1 {
						return "value", nil
					}
					<-ctx.Done()
					return test.result(ctx)
				}
				store := run.NewMemoryStore()
				original := conformancetest.Runtime(t, run.Config{Store: store})
				handle := start(t, original, compile(original, operation.ReadOnly, read), 1)
				synctest.Wait()
				if err := original.Close(t.Context()); err != nil {
					t.Fatal(err)
				}
				replacement := conformancetest.Runtime(t, run.Config{Store: store})
				recovered := require(replacement.Recover(t.Context(), compile(replacement, operation.ReadOnly, read), handle.ID()))
				effect, unknown := pendingUnknown(t, replacement, recovered.ID())
				if unknown != test.repeated {
					t.Fatalf("unknown = %t", unknown)
				}
				if unknown {
					if err := recovered.ReplayUnknownEffect(t.Context(), effect); err != nil {
						t.Fatal(err)
					}
					if len(attempts) != 2 || attempts[0] != attempts[1] {
						t.Fatalf("attempts = %v", attempts)
					}
				}
				result := require(recovered.Await(t.Context()))
				if failure, failed := result.Termination().Failure(); failed != test.failed || failed && failure.Message() != denied.Error() {
					t.Fatalf("failure = %v", failure)
				}
			})
		})
	}
}

func TestCancelingAReadLeavesNothingUnknown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runtime := conformancetest.Runtime(t, run.Config{})
		handle := start(t, runtime, compile(runtime, operation.ReadOnly, func(ctx context.Context, _ operation.Request[int]) (int, error) {
			<-ctx.Done()
			return 0, ctx.Err()
		}), 1)
		synctest.Wait()
		if err := handle.Cancel(t.Context(), run.Cancellation{Target: handle.ID(), Reason: "no longer needed"}); err != nil {
			t.Fatal(err)
		}
		if status := require(handle.Await(t.Context())).Termination().Status(); status != run.StatusCanceled {
			t.Fatalf("status = %s", status)
		}
		if _, unknown := pendingUnknown(t, runtime, handle.ID()); unknown {
			t.Fatal("a canceled read left an outcome to reconcile")
		}
	})
}

func TestCallRequiresItsDeclaredCapabilities(t *testing.T) {
	capabilities := require(run.NewCapabilitySet(require(run.ParseCapability("test.write"))))
	for _, granted := range []run.CapabilitySet{{}, capabilities} {
		runtime := conformancetest.Runtime(t, run.Config{Capabilities: granted})
		calls := 0
		program := require(operation.Compile(runtime.Compiler(), operation.Config[int, int]{
			Name: "test.write", Description: "Write once.", RequiredCapabilities: capabilities,
			Perform: func(_ context.Context, request operation.Request[int]) (int, error) {
				calls++
				return request.Input, nil
			},
		}))
		status := require(start(t, runtime, program, 1).Await(t.Context())).Termination().Status()
		if want := granted.Allows(capabilities); (status == run.StatusCompleted) != want || (calls == 1) != want {
			t.Fatalf("granted %v: status %s after %d calls", granted.Values(), status, calls)
		}
	}
}

func TestDeclarationIdentifiesThePolicyAndRejectsIncompleteConfigs(t *testing.T) {
	runtime := conformancetest.Runtime(t, run.Config{})
	echo := func(_ context.Context, request operation.Request[int]) (int, error) { return request.Input, nil }
	if compile(runtime, operation.AtMostOnce, echo).ProgramRef() == compile(runtime, operation.Idempotent, echo).ProgramRef() {
		t.Fatal("the replay policy is absent from the program identity")
	}
	for name, config := range map[string]operation.Config[int, int]{
		"no call":        {Name: "test.call", Description: "Call."},
		"unknown safety": {Name: "test.call", Description: "Call.", Perform: echo, Safety: operation.ReadOnly + 1},
	} {
		if program, err := operation.Compile(runtime.Compiler(), config); !errors.Is(err, run.ErrInvalidProgram) || program.Valid() {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := operation.Compile(runtime.Compiler(), operation.Config[int, int]{Name: "invalid name", Description: "Call.", Perform: echo}); err == nil {
		t.Error("an invalid name was compiled")
	}
}

func TestStepAcceptsOnlyTheCompletionOfItsCall(t *testing.T) {
	runtime := conformancetest.Runtime(t, run.Config{})
	definition := compile(runtime, operation.AtMostOnce, func(context.Context, operation.Request[string]) (int, error) { return 0, nil }).Definition()
	root := require(run.ParseProcessID("root"))
	first := run.Turn{Process: root, Step: 1}
	output := require(run.EncodePayload(7))
	succeeded := require(run.NewSettlement(run.SettlementStatusSucceeded, output))
	refusal := run.NewFailureClassification(run.FailureKindExternal, "test.refused").Failure("refused")
	answer := func(index uint32, outcome run.Settlement) run.Message {
		return run.Completion{Effect: first.EffectID(index), Outcome: outcome}
	}
	step := func(messages ...run.Message) (run.Transition, error) {
		execution := require(definition.Start(require(run.EncodePayload("input"))))
		require(execution.Step(t.Context(), first))
		return execution.Step(t.Context(), run.Turn{Process: root, Step: 2, Messages: require(run.NewInbox(messages...))})
	}
	if value, completed := require(step(answer(0, succeeded))).Output(); !completed || !value.Equal(output) {
		t.Fatalf("completed=%t output=%s", completed, value.JSON())
	}
	if failure, failed := require(step(answer(0, require(run.NewFailedSettlement(refusal, run.Payload{}))))).Failure(); !failed || failure != refusal {
		t.Fatalf("failed=%t failure=%v", failed, failure)
	}
	for name, messages := range map[string][]run.Message{
		"no answer":    nil,
		"two answers":  {answer(0, succeeded), answer(1, succeeded)},
		"other effect": {answer(1, succeeded)},
		"signal":       {require(run.NewSignal(run.SignalConfig{ID: require(run.ParseSignalID("unexpected")), Payload: output}))},
	} {
		if _, err := step(messages...); !errors.Is(err, operation.ErrInvalidProtocol) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestDefinitionReplaysItsOnlyCall(t *testing.T) {
	program := compile(conformancetest.Runtime(t, run.Config{}), operation.ReadOnly, func(context.Context, operation.Request[int]) (int, error) { return 0, nil })
	definition := program.Definition()
	process := require(run.ParseProcessID("operation-test"))
	first := run.Turn{Process: process, Step: 1}
	completion := func(effect run.EffectID) run.Completion {
		return run.Completion{Effect: effect, Outcome: require(run.NewSettlement(run.SettlementStatusSucceeded, require(run.EncodePayload(9))))}
	}
	second := func(messages ...run.Message) run.Turn {
		return run.Turn{Process: process, Step: 2, Messages: require(run.NewInbox(messages...))}
	}
	input := require(run.EncodePayload(1))
	execution := require(definition.Start(input))
	require(execution.Step(t.Context(), first))
	state := require(execution.Snapshot())
	waiting := runtest.RestorePoint(input, state, process, first.EffectID(0).Position())
	conformancetest.CheckRestoreCancellation(t, definition, waiting)
	external := require(run.NewSignal(run.SignalConfig{ID: require(run.ParseSignalID("external")), Payload: input}))
	runtest.RunDefinitionConformance(t, runtest.DefinitionConformanceConfig{
		Definition: definition, Input: input, InitialTurn: first, FollowingTurns: []run.Turn{second(completion(first.EffectID(0)))},
		RestoredCases: []runtest.ExecutionConformanceCase{{Name: "awaiting the call", Point: waiting, Turn: second(completion(first.EffectID(0)))}},
		RejectedCases: []runtest.RejectedStepConformanceCase{
			{Name: "no completion", Point: waiting, Turn: second(), FailureKind: run.FailureKindContract, FailureCode: "operation.protocol.invalid"},
			{Name: "external input", Point: waiting, Turn: second(external), FailureKind: run.FailureKindContract, FailureCode: "operation.protocol.invalid"},
			{Name: "another effect", Point: waiting, Turn: second(completion(first.EffectID(1))), FailureKind: run.FailureKindContract, FailureCode: "operation.protocol.invalid"},
		},
	})
	for _, effects := range [][]run.EffectPosition{nil, {second().EffectID(0).Position()}, {first.EffectID(1).Position()}, {first.EffectID(0).Position(), first.EffectID(1).Position()}} {
		if _, err := definition.Restore(t.Context(), runtest.RestorePoint(input, state, process, effects...)); !errors.Is(err, operation.ErrInvalidExecutionState) {
			t.Errorf("restored effects %v: %v", effects, err)
		}
	}
	for _, raw := range []string{`null`, `{"call":"operation-test/1/0"}`} {
		point := waiting
		point.State = require(run.NewExecutionState(state.Kind(), require(run.ParsePayload([]byte(raw)))))
		if _, err := definition.Restore(t.Context(), point); !errors.Is(err, operation.ErrInvalidExecutionState) {
			t.Errorf("restored state %s: %v", raw, err)
		}
	}
}
