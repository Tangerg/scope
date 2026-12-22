package runtest

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

const (
	fixtureKind                  = "runtest.fixture"
	conformanceBuild   run.Build = "runtest.log"
	conformanceTimeout           = 10 * time.Second
)

// newRuntime returns a Runtime that ends with the test.
func newRuntime(t *testing.T, config run.Config) *run.Runtime {
	t.Helper()
	config.Build = conformanceBuild
	runtime, err := run.New(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), conformanceTimeout)
		defer cancel()
		if closeErr := runtime.Close(ctx); closeErr != nil {
			t.Error(closeErr)
		}
	})
	return runtime
}

func startID(key string) run.StartID { return run.StartID{Scope: "runtest", Key: key} }

func startFixture(t *testing.T, runtime *run.Runtime, program run.Program[run.Payload, run.Payload], key string) *run.Handle[run.Payload] {
	t.Helper()
	handle, err := runtime.Start(t.Context(), program, run.StartRequest[run.Payload]{ID: startID(key), Input: fixtureInput(t)})
	if err != nil {
		t.Fatal(err)
	}
	return handle
}

func succeedingDispatcher(t *testing.T) *ScriptedDispatcher {
	t.Helper()
	settlement := newSettlement(t, run.SettlementStatusSucceeded, "result")
	dispatcher, err := NewScriptedDispatcher(ScriptedDispatcherConfig{Calls: []ScriptedCall{{Settlement: settlement}}})
	if err != nil {
		t.Fatal(err)
	}
	return dispatcher
}

func newSettlement(t *testing.T, status run.SettlementStatus, value any) run.Settlement {
	t.Helper()
	settlement, err := run.NewSettlement(status, encodePayload(t, value))
	if err != nil {
		t.Fatal(err)
	}
	return settlement
}

func fixtureInput(t *testing.T) run.Payload {
	t.Helper()
	return encodePayload(t, "input")
}

func encodePayload(t *testing.T, value any) run.Payload {
	t.Helper()
	payload, err := run.EncodePayload(value)
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func fixtureWaitKey(t *testing.T) run.WaitKey {
	t.Helper()
	key, err := run.ParseWaitKey("answer")
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// fixtureMode is how a fixture reaches its completion.
type fixtureMode string

const (
	fixtureCompletes  fixtureMode = "complete"
	fixtureDispatches fixtureMode = "dispatch"
	fixtureWaits      fixtureMode = "wait"
	// fixtureDiverges completes with another output each time a Step runs, so
	// replaying it cannot reproduce the log.
	fixtureDiverges fixtureMode = "diverge"
)

type fixtureDefinition struct {
	descriptor run.Descriptor
	mode       fixtureMode
	// replay is the policy a dispatching fixture declares for its Effect.
	replay run.ReplayPolicy
	// steps numbers every Step a diverging fixture runs.
	steps atomic.Uint64
}

func newFixtureDefinition(t *testing.T, mode fixtureMode) *fixtureDefinition {
	t.Helper()
	schema, err := jsonschema.For[string]()
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := run.NewDescriptor(run.DescriptorConfig{Name: fixtureKind, Description: "Exercise the execution contract.", InputSchema: schema, OutputSchema: schema, SignalSchema: schema})
	if err != nil {
		t.Fatal(err)
	}
	return &fixtureDefinition{descriptor: descriptor, mode: mode, replay: run.ReplayPolicyNever}
}

// bind returns the same Program every time, whichever Runtime it runs on.
func (f *fixtureDefinition) bind(t *testing.T, dispatcher run.Dispatcher) run.Program[run.Payload, run.Payload] {
	t.Helper()
	program, err := conformanceBuild.Bind[run.Payload, run.Payload](run.BindingConfig{Definition: f, Dispatcher: dispatcher, Revision: "one", Configuration: f.mode})
	if err != nil {
		t.Fatal(err)
	}
	return program
}

func (f *fixtureDefinition) Descriptor() run.Descriptor { return f.descriptor }

func (f *fixtureDefinition) Start(input run.Payload) (run.Execution, error) {
	return &fixtureExecution{definition: f, input: input}, nil
}

func (f *fixtureDefinition) Restore(_ context.Context, point run.RestorePoint) (run.Execution, error) {
	value, err := point.State.Decode[fixtureState](fixtureKind)
	if err != nil {
		return nil, err
	}
	return &fixtureExecution{definition: f, input: point.Input, state: value}, nil
}

type fixtureState struct {
	Waiting bool `json:"waiting"`
}

type fixtureExecution struct {
	definition *fixtureDefinition
	input      run.Payload
	state      fixtureState
}

func (f *fixtureExecution) Step(_ context.Context, turn run.Turn) (run.Transition, error) {
	consumed := uint32(turn.Messages.Len())
	switch f.definition.mode {
	case fixtureCompletes:
		return run.Complete(consumed, f.input)
	case fixtureDiverges:
		output, err := run.EncodePayload(fmt.Sprint(f.definition.steps.Add(1)))
		if err != nil {
			return run.Transition{}, err
		}
		return run.Complete(consumed, output)
	case fixtureDispatches:
		if !f.state.Waiting {
			f.state.Waiting = true
			call, err := run.EncodePayload("call")
			if err != nil {
				return run.Transition{}, err
			}
			effect, err := run.NewDispatcherEffect(call, run.EffectPolicy{Replay: f.definition.replay})
			if err != nil {
				return run.Transition{}, err
			}
			return run.Yield(consumed, []run.Effect{effect})
		}
		if turn.Messages.Len() == 0 {
			return run.Yield(0, nil)
		}
		if turn.Messages.Len() != 1 {
			return run.Transition{}, run.ErrInvalidMessage
		}
		completion, ok := turn.Messages.At(0).(run.Completion)
		if !ok || completion.Outcome.Status() != run.SettlementStatusSucceeded {
			return run.Transition{}, run.ErrInvalidMessage
		}
		payload := completion.Outcome.Payload()
		return run.Complete(consumed, payload)
	case fixtureWaits:
		key, err := run.ParseWaitKey("answer")
		if err != nil {
			return run.Transition{}, err
		}
		if !f.state.Waiting {
			f.state.Waiting = true
			return run.Yield(consumed, nil, run.Wait{Key: key})
		}
		if turn.Messages.Len() != 1 {
			return run.Transition{}, run.ErrInvalidMessage
		}
		signal, ok := turn.Messages.At(0).(run.Signal)
		if !ok || signal.Wait() != key {
			return run.Transition{}, run.ErrInvalidMessage
		}
		return run.Complete(consumed, signal.Payload())
	default:
		return run.Transition{}, run.ErrInvalidTransition
	}
}

func (f *fixtureExecution) Snapshot() (run.ExecutionState, error) {
	return run.NewExecutionState(fixtureKind, f.state)
}
