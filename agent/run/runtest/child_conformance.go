package runtest

import (
	"context"
	"errors"
	"testing"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

const childFixtureKind = "runtest.child"

func runChildConformance(t *testing.T, factory func(*testing.T) run.Store) {
	t.Run("reaped children stay absent after recovery", func(t *testing.T) { checkReapRecovery(t, factory(t)) })
	t.Run("descendant exits precede their parents", func(t *testing.T) { checkChildExitOrder(t, factory(t)) })
	t.Run("one Step cannot name a child twice", func(t *testing.T) { checkDuplicateChildKey(t, factory(t)) })
	t.Run("reaped child paths cannot be reused", func(t *testing.T) { checkReapedChildKey(t, factory(t)) })
	t.Run("canceling joins blocked child admission", func(t *testing.T) { checkChildAdmissionCancellation(t, factory(t)) })
}

func checkChildAdmissionCancellation(t *testing.T, store run.Store) {
	entered, returned := make(chan struct{}), make(chan struct{})
	admitter := run.ProcessAdmitterFunc(func(ctx context.Context, admission run.ProcessAdmission) error {
		if admission.ProcessID().IsRoot() {
			return nil
		}
		close(entered)
		defer close(returned)
		<-ctx.Done()
		return ctx.Err()
	})
	runtime, program := childRuntime(t, run.Config{Store: store, ProcessAdmitter: admitter}, childScenario{Depth: 1})
	ctx, cancel := context.WithTimeout(t.Context(), conformanceTimeout)
	defer cancel()
	handle, err := runtime.Start(ctx, program, run.StartRequest[run.Payload]{ID: run.StartID{Scope: "runtest", Key: "cancel-child-admission"}, Input: conformanceInput(t)})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("child admission was not called")
	}
	if cancelErr := handle.Cancel(ctx, run.Cancellation{Target: handle.ID(), Reason: "stop the child admission"}); cancelErr != nil {
		t.Fatal(cancelErr)
	}
	result, err := handle.Await(ctx)
	if err != nil || result.Termination().Status() != run.StatusCanceled {
		t.Fatalf("root canceled status=%s error=%v", result.Termination().Status(), err)
	}
	select {
	case <-returned:
	default:
		t.Fatal("root Exit preceded its child admission callback returning")
	}
	log := loadStoreLog(t, store, handle.ID())
	rejected := 0
	for _, entry := range log.Entries {
		switch record := entry.Record.(type) {
		case run.Spawned:
			t.Fatal("canceled admission started its child")
		case run.EffectSettled:
			if record.Outcome.Status() != run.SettlementStatusFailed {
				t.Fatal("canceled local child start did not have a definite rejection")
			}
			rejected++
		}
	}
	if rejected != 1 {
		t.Fatalf("child start rejection count=%d, want 1", rejected)
	}
}

func checkReapRecovery(t *testing.T, store run.Store) {
	gate := newAppendBarrier(store, func(batch run.Batch) bool {
		for _, entry := range batch.Entries() {
			// Only the Step that consumes the child's Exit continues.
			if step, ok := entry.Record.(run.Stepped); ok && step.Process.IsRoot() && step.Transition.Kind() == run.TransitionKindContinue {
				return true
			}
		}
		return false
	}, cutAfterAppend)
	defer gate.abort()
	runtime, program := childRuntime(t, run.Config{Store: gate}, childScenario{Depth: 1})
	handle, err := runtime.Start(t.Context(), program, run.StartRequest[run.Payload]{ID: run.StartID{Scope: "runtest", Key: "reap"}, Input: conformanceInput(t)})
	if err != nil {
		t.Fatal(err)
	}
	gate.await(t)
	log, err := runtime.History(t.Context(), handle.ID())
	if err != nil {
		t.Fatal(err)
	}
	var child run.ProcessID
	view, err := log.Walk(func(entry run.Entry, consumed run.Inbox) error {
		for _, message := range consumed.All {
			if exit, ok := message.(run.Exit); ok {
				child = exit.Child
			}
		}
		return nil
	})
	if err != nil || !child.Valid() || view.Status.Terminal() {
		t.Fatalf("parent has not consumed the exit: %v, %v", child, err)
	}
	recoveredRuntime, recoveredProgram := childRuntime(t, run.Config{Store: store}, childScenario{Depth: 1})
	recovered, err := recoveredRuntime.Recover(t.Context(), recoveredProgram, handle.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, awaitErr := recovered.Await(t.Context()); awaitErr != nil {
		t.Fatal(awaitErr)
	}
	inspection, err := recoveredRuntime.Inspect(t.Context(), recovered.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := inspection.Process(child); exists {
		t.Fatal("recovery resurrected a reaped child")
	}
	if len(inspection.Processes) != 1 {
		t.Fatalf("active materialization retained %d processes, want root only", len(inspection.Processes))
	}
	gate.abort()
	if _, err := handle.Await(t.Context()); !errors.Is(err, errConformanceCrash) {
		t.Fatal(err)
	}
}

func checkChildExitOrder(t *testing.T, store run.Store) {
	runtime, program := childRuntime(t, run.Config{Store: store}, childScenario{Depth: 2})
	handle, err := runtime.Start(t.Context(), program, run.StartRequest[run.Payload]{ID: run.StartID{Scope: "runtest", Key: "structured"}, Input: conformanceInput(t)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	log := loadStoreLog(t, store, handle.ID())
	var exits []run.ProcessID
	for _, entry := range log.Entries {
		if exited, ok := entry.Record.(run.Exited); ok {
			exits = append(exits, exited.Process)
		}
	}
	if len(exits) != 3 {
		t.Fatalf("exit count=%d", len(exits))
	}
	for index, depth := range []uint32{2, 1, 0} {
		if exits[index].Depth() != depth {
			t.Fatalf("exit order=%v", exits)
		}
	}
}

// A Step that names one child twice fails its Process before any start.
func checkDuplicateChildKey(t *testing.T, store run.Store) {
	if children := runRejectedChildKey(t, store, childScenario{Depth: 1, Duplicate: true}); children != 0 {
		t.Fatalf("a rejected Step started %d children", children)
	}
}

func checkReapedChildKey(t *testing.T, store run.Store) {
	if children := runRejectedChildKey(t, store, childScenario{Depth: 1, Reuse: true}); children != 1 {
		t.Fatalf("same path was started %d times", children)
	}
}

func runRejectedChildKey(t *testing.T, store run.Store, scenario childScenario) int {
	t.Helper()
	runtime, program := childRuntime(t, run.Config{Store: store}, scenario)
	handle, err := runtime.Start(t.Context(), program, run.StartRequest[run.Payload]{ID: run.StartID{Scope: "runtest", Key: "child-key"}, Input: conformanceInput(t)})
	if err != nil {
		t.Fatal(err)
	}
	result, err := handle.Await(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if failure, failed := result.Termination().Failure(); !failed || failure.Kind() != run.FailureKindContract {
		t.Fatalf("a claimed child key ended with %v", result.Termination().Status())
	}
	children := 0
	for _, entry := range loadStoreLog(t, store, handle.ID()).Entries {
		if _, ok := entry.Record.(run.Spawned); ok {
			children++
		}
	}
	return children
}

// childScenario starts a chain of Depth processes over one leaf. The leaf's
// parent alone violates the key contract, in its first Step or after reaping.
type childScenario struct {
	Depth     int
	Duplicate bool
	Reuse     bool
	Wait      bool
}

func childRuntime(t *testing.T, config run.Config, scenario childScenario) (*run.Runtime, run.Program[run.Payload, run.Payload]) {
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
	mode := recoveryComplete
	if scenario.Wait {
		mode = recoveryWait
	}
	leaf := newRecoveryDefinition(t, mode)
	program, err := run.Bind[run.Payload, run.Payload](runtime.Compiler(), run.BindingConfig{Definition: leaf, Revision: "one", Configuration: leaf.mode})
	if err != nil {
		t.Fatal(err)
	}
	for level := range scenario.Depth {
		lowest := level == 0
		definition := newChildDefinition(t, program)
		definition.duplicate, definition.reuse = lowest && scenario.Duplicate, lowest && scenario.Reuse
		program, err = run.Bind[run.Payload, run.Payload](runtime.Compiler(), run.BindingConfig{Definition: definition, Children: []run.Program[run.Payload, run.Payload]{program}, Revision: "one", Configuration: scenario})
		if err != nil {
			t.Fatal(err)
		}
	}
	return runtime, program
}

type childDefinition struct {
	descriptor run.Descriptor
	child      run.Program[run.Payload, run.Payload]
	duplicate  bool
	reuse      bool
}

func newChildDefinition(t *testing.T, child run.Program[run.Payload, run.Payload]) *childDefinition {
	t.Helper()
	schema, err := jsonschema.For[string]()
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := run.NewDescriptor(run.DescriptorConfig{Name: childFixtureKind, Description: "Exercise structured child ownership.", InputSchema: schema, OutputSchema: schema})
	if err != nil {
		t.Fatal(err)
	}
	return &childDefinition{descriptor: descriptor, child: child}
}

func (c *childDefinition) Descriptor() run.Descriptor { return c.descriptor }

func (c *childDefinition) Start(input run.Payload) (run.Execution, error) {
	return &childExecution{definition: c, input: input}, nil
}

func (c *childDefinition) Restore(_ context.Context, point run.RestorePoint) (run.Execution, error) {
	value, err := point.State.Decode[childState](childFixtureKind)
	if err != nil {
		return nil, err
	}
	return &childExecution{definition: c, input: point.Input, state: value}, nil
}

type childState struct {
	Started bool `json:"started"`
	Exited  bool `json:"exited"`
}

type childExecution struct {
	definition *childDefinition
	input      run.Payload
	state      childState
}

func (c *childExecution) Step(_ context.Context, turn run.Turn) (run.Transition, error) {
	switch {
	case !c.state.Started:
		c.state.Started = true
		return c.start(c.definition.duplicate)
	case !c.state.Exited:
		exit, ok := turn.Messages.At(0).(run.Exit)
		if !ok || turn.Messages.Len() != 1 || exit.Termination.Status() != run.StatusCompleted {
			return run.Transition{}, run.ErrInvalidMessage
		}
		c.state.Exited = true
		return run.Continue(1)
	case c.definition.reuse:
		return c.start(false)
	default:
		return run.Complete(0, c.input)
	}
}

func (c *childExecution) start(twice bool) (run.Transition, error) {
	key, err := run.ParseChildKey("child")
	if err != nil {
		return run.Transition{}, err
	}
	effect, err := run.NewChildStartEffect(run.ChildSpec{Key: key, ProgramRef: c.definition.child.ProgramRef(), Input: c.input})
	if err != nil {
		return run.Transition{}, err
	}
	effects := []run.Effect{effect}
	if twice {
		effects = append(effects, effect)
	}
	return run.Yield(0, effects)
}

func (c *childExecution) Snapshot() (run.ExecutionState, error) {
	return run.NewExecutionState(childFixtureKind, c.state)
}
