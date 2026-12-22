package run

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestCheckpointPriorityDoesNotDependOnAnEmptyMailbox(t *testing.T) {
	for _, test := range []struct {
		name       string
		cancelHost bool
		stop       bool
		wantRecord RecordKind
	}{
		{name: "checkpoint", wantRecord: RecordKindCheckpoint},
		{name: "host cancellation", cancelHost: true, wantRecord: RecordKindControlRequested},
		{name: "writer stop", stop: true},
		{name: "cancellation before writer stop", cancelHost: true, stop: true, wantRecord: RecordKindControlRequested},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := NewMemoryStore()
			runtime := kernelRuntime(t, Config{Store: store, CheckpointInterval: 1})
			input := controlValue(EncodePayload(0))
			effect := controlValue(NewDispatcherEffect(input, replayNever))
			settlement := controlValue(NewSettlement(SettlementStatusSucceeded, input))
			transition := controlValue(Yield(0, []Effect{effect}))
			program := controlValue(runtime.Build().Bind[int, int](BindingConfig{
				Definition: &boundaryDefinition{descriptor: kernelDescriptor(t, "test.checkpoint_priority"), step: func(context.Context, Turn) (Transition, error) {
					return transition, nil
				}},
				Dispatcher: DispatcherFunc(func(context.Context, EffectRequest, DeltaEmitter) (Settlement, error) {
					return settlement, nil
				}), Revision: "checkpoint",
			}))
			root := hostStartID().Root()
			started := Started{Process: root, Program: program.Ref(), Input: input, Limits: DefaultTreeLimits(), At: time.Unix(1, 0).UTC()}
			initial := controlValue(NewBatch(root, 0, 0, started, Activated{}))
			committed := controlValue(NewBatch(root, 1, 2, Stepped{Process: root, Step: 1, Transition: transition, At: started.At}))
			for _, batch := range []Batch{initial, committed} {
				if err := store.Append(t.Context(), batch); err != nil {
					t.Fatal(err)
				}
			}
			log, found, err := store.Load(t.Context(), root)
			if err != nil || !found {
				t.Fatal(found, err)
			}
			state := controlValue(restoreTree(t.Context(), runtime.config.ProgramResolver, program.Erase(), log))
			host, cancel := context.WithCancel(t.Context())
			defer cancel()
			tree := newTreeWriter(host, runtime, state)
			defer tree.stop()
			tree.checkpointAfter = 1
			_, stopDispatch := context.WithCancel(tree.ctx)
			defer stopDispatch()
			pending := EffectID{Process: root, Step: 1}
			tree.jobs[pending] = &dispatchJob{cancel: stopDispatch}
			tree.commands <- commandRequest{ctx: t.Context(), process: root, command: controlCommand{kind: ControlKindPause, reason: "queued pause"}, reply: make(chan commandResponse, 1)}
			tree.results <- dispatchResult{effect: pending, settled: controlValue(state.limits.freeze(EffectSettled{ID: pending, Outcome: settlement, At: started.At}))}
			if test.cancelHost {
				cancel()
			}
			if test.stop {
				tree.stop()
			}
			if !tree.servePending() || tree.failure != nil {
				t.Fatalf("priority action failed: %v", tree.failure)
			}
			if len(tree.commands) != 1 || len(tree.results) != 1 || tree.stopping != test.stop {
				t.Fatalf("mailbox displaced the priority action: commands=%d results=%d stopping=%v", len(tree.commands), len(tree.results), tree.stopping)
			}
			var records []RecordKind
			for entry, err := range store.Read(t.Context(), root, log.Head()) {
				if err != nil {
					t.Fatal(err)
				}
				records = append(records, entry.Record.recordKind())
			}
			if test.wantRecord == "" {
				if len(records) != 0 {
					t.Fatalf("writer stop published records: %v", records)
				}
			} else if len(records) != 1 || records[0] != test.wantRecord {
				t.Fatalf("priority records=%v, want %s", records, test.wantRecord)
			}
		})
	}
}

func TestHostCancellationIsRecordedOnce(t *testing.T) {
	store := NewMemoryStore()
	runtime := kernelRuntime(t, Config{Store: store})
	program := treeFixtureProgram(t, runtime, 0, true, false, Budget{})
	started := Started{Process: hostStartID().Root(), Program: program.Ref(), Input: controlValue(EncodePayload(0)), Limits: runtime.config.TreeLimits, At: recordedNow()}
	host, cancel := context.WithCancel(t.Context())
	tree := newTreeWriter(host, runtime, newTreeState(started))
	defer tree.cancel()
	if err := tree.record(t.Context(), started, Activated{}); err != nil {
		t.Fatal(err)
	}
	root := tree.state.rootProcess
	tree.steps[root] = func() {}
	cancel()
	// The canceled Step reports before the owner has looked at its Host.
	tree.handleResults(stepResult{process: root, failure: stepFailure(host.Err(), failureExecutionStepFailed)})
	tree.servePending()
	if tree.failure != nil {
		t.Fatal(tree.failure)
	}
	log := controlValue(runtime.History(t.Context(), started.Process))
	requests := 0
	for _, entry := range log.Entries {
		if _, control := entry.Record.(ControlRequested); control {
			requests++
		}
	}
	if requests != 1 {
		t.Fatalf("one host cancellation was recorded %d times", requests)
	}
}

func TestCheckpointDrainsRunningStepsBeforeStartingMore(t *testing.T) {
	for _, outcome := range []Status{StatusCompleted, StatusFailed, StatusCanceled} {
		t.Run(outcome.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				store := NewMemoryStore()
				runtime := kernelRuntime(t, Config{Store: store, CheckpointInterval: 1})
				slowEntered, fastEntered, releaseSlow := make(chan struct{}), make(chan struct{}), make(chan struct{})
				var fastSteps atomic.Uint64
				slow := controlValue(runtime.Build().Bind[int, int](BindingConfig{
					Definition: &boundaryDefinition{descriptor: kernelDescriptor(t, "test.checkpoint_slow"), step: func(ctx context.Context, _ Turn) (Transition, error) {
						close(slowEntered)
						// The gate controls scheduling; it never selects transition data.
						select {
						case <-ctx.Done():
							return Transition{}, ctx.Err()
						case <-releaseSlow:
						}
						if outcome == StatusFailed {
							return Transition{}, errors.New("checkpoint fixture step failed")
						}
						return Complete(0, controlValue(EncodePayload(1)))
					}}, Revision: "checkpoint",
				}))
				fast := controlValue(runtime.Build().Bind[int, int](BindingConfig{
					Definition: &boundaryDefinition{descriptor: kernelDescriptor(t, "test.checkpoint_fast"), step: func(ctx context.Context, turn Turn) (Transition, error) {
						fastSteps.Add(1)
						if turn.Step > 1 {
							return Complete(uint32(turn.Messages.Len()), controlValue(EncodePayload(2)))
						}
						select {
						case <-ctx.Done():
							return Transition{}, ctx.Err()
						case <-slowEntered:
						}
						close(fastEntered)
						return Yield(0, []Effect{controlValue(NewDispatcherEffect(controlValue(EncodePayload(0)), replayNever))})
					}},
					Dispatcher: DispatcherFunc(func(context.Context, EffectRequest, DeltaEmitter) (Settlement, error) {
						return NewSettlement(SettlementStatusSucceeded, controlValue(EncodePayload(0)))
					}), Revision: "checkpoint",
				}))
				children := []Program[Payload, Payload]{slow.Erase(), fast.Erase()}
				parent := controlValue(runtime.Build().Bind[int, int](BindingConfig{
					Children: children,
					Definition: &checkpointParentDefinition{
						fixture:     treeFixtureDefinition{descriptor: kernelDescriptor(t, "test.checkpoint_parent"), children: children},
						fastEntered: fastEntered,
					}, Revision: "checkpoint",
				}))
				ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
				defer cancel()
				handle := controlValue(runtime.Start(ctx, parent, StartRequest[int]{ID: hostStartID()}))
				synctest.Wait()
				if got := fastSteps.Load(); got != 1 {
					t.Fatalf("started %d fast Steps while a due checkpoint waited for its running sibling", got)
				}
				fastID := controlValue(handle.ID().Child(controlValue(ParseChildKey("child-1"))))
				inspection := controlValue(runtime.Inspect(ctx, handle.ID()))
				fastProcess, found := inspection.Process(fastID)
				if !found || fastProcess.Usage != (Usage{CommittedSteps: 1, PreparedEffects: 1, AcceptedMessages: 1}) || len(fastProcess.PendingEffects) != 0 {
					t.Fatalf("checkpoint barrier blocked effect settlement: %+v", fastProcess)
				}
				before := inspection.Head
				if err := handle.Pause(ctx, "exercise checkpoint barrier controls"); err != nil {
					t.Fatal(err)
				}
				if err := handle.Resume(ctx); err != nil {
					t.Fatal(err)
				}
				if outcome == StatusCanceled {
					if err := handle.Cancel(ctx, Cancellation{Target: handle.ID(), Reason: "cancel while checkpoint drains"}); err != nil {
						t.Fatal(err)
					}
				} else {
					close(releaseSlow)
				}
				result := controlValue(handle.Await(ctx))
				wantStatus := StatusCompleted
				if outcome == StatusCanceled {
					wantStatus = StatusCanceled
				}
				if result.Termination().Status() != wantStatus {
					t.Fatalf("terminal result=%v, want %v", result.Termination().Status(), wantStatus)
				}
				checkpointed := false
				for entry, err := range store.Read(ctx, handle.ID(), before) {
					if err != nil {
						t.Fatal(err)
					}
					if _, ok := entry.Record.(Checkpoint); ok {
						checkpointed = true
					}
					if step, ok := entry.Record.(Stepped); ok && step.Process == fastID && !checkpointed {
						t.Fatal("new work committed before the pending checkpoint")
					}
				}
				if !checkpointed {
					t.Fatal("drained Steps did not release the pending checkpoint")
				}
			})
		})
	}
}

func TestASnapshotFailureEndsOnlyItsProcess(t *testing.T) {
	for name, transition := range map[string]Transition{
		"ready":   controlValue(Continue(0)),
		"waiting": controlValue(Yield(0, nil, kernelWait())),
	} {
		t.Run(name, func(t *testing.T) { checkSnapshotFailure(t, transition) })
	}
}

func checkSnapshotFailure(t *testing.T, transition Transition) {
	t.Helper()
	runtime := kernelRuntime(t, Config{CheckpointInterval: 1})
	broken := controlValue(runtime.Build().Bind[int, int](BindingConfig{
		Definition: &checkpointFailureDefinition{descriptor: kernelDescriptor(t, "test.checkpoint_failure"), transition: transition, failure: errors.New("state exceeds its limit")}, Revision: "checkpoint",
	}))
	sibling := treeFixtureProgram(t, runtime, 0, false, false, Budget{})
	program := treeFixtureParent(t, runtime, false, Budget{}, broken.Erase(), sibling.Erase())
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	handle := controlValue(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
	if exits := controlValue(controlValue(handle.Await(ctx)).Output()); exits != 2 {
		t.Fatalf("the parent saw %d exits", exits)
	}
	history := controlValue(runtime.History(ctx, handle.ID()))
	steps, checkpoints := 0, 0
	for _, entry := range history.Entries {
		switch record := entry.Record.(type) {
		case Checkpoint:
			checkpoints++
		case Stepped:
			if record.Process == controlValue(handle.ID().Child(controlValue(ParseChildKey("child-0")))) {
				steps++
			}
		case Exited:
			key, child := record.Process.Key()
			failure, failed := record.Termination.Failure()
			if broken := child && key.String() == "child-0"; failed != broken || failed && failure.Classification() != failureRuntimeProcessSnapshotFailed {
				t.Errorf("%s ended with %+v", record.Process, record.Termination)
			}
		}
	}
	if steps != 1 || checkpoints == 0 {
		t.Fatalf("the broken process took %d steps and the tree %d checkpoints", steps, checkpoints)
	}
	if err := runtime.VerifyRecovery(ctx, program, history); err != nil {
		t.Fatal(err)
	}
}

const checkpointFailureStateKind = "test.checkpoint_failure"

type checkpointFailureDefinition struct {
	descriptor Descriptor
	transition Transition
	failure    error
}

func (c *checkpointFailureDefinition) Descriptor() Descriptor { return c.descriptor }

func (c *checkpointFailureDefinition) Start(Payload) (Execution, error) {
	return &checkpointFailureExecution{transition: c.transition, failure: c.failure}, nil
}

func (c *checkpointFailureDefinition) Restore(_ context.Context, point RestorePoint) (Execution, error) {
	advanced, err := point.State.Decode[bool](checkpointFailureStateKind)
	if err != nil {
		return nil, err
	}
	return &checkpointFailureExecution{advanced: advanced, transition: c.transition, failure: c.failure}, nil
}

type checkpointFailureExecution struct {
	advanced   bool
	transition Transition
	failure    error
}

func (c *checkpointFailureExecution) Step(context.Context, Turn) (Transition, error) {
	c.advanced = true
	return c.transition, nil
}

func (c *checkpointFailureExecution) Snapshot() (ExecutionState, error) {
	if c.advanced {
		return ExecutionState{}, c.failure
	}
	return NewExecutionState(checkpointFailureStateKind, c.advanced)
}

type checkpointParentDefinition struct {
	fixture     treeFixtureDefinition
	fastEntered <-chan struct{}
}

func (c *checkpointParentDefinition) Descriptor() Descriptor { return c.fixture.Descriptor() }

func (c *checkpointParentDefinition) Start(input Payload) (Execution, error) {
	fixture, err := c.fixture.Start(input)
	if err != nil {
		return nil, err
	}
	return &checkpointParentExecution{fixture: fixture, fastEntered: c.fastEntered}, nil
}

func (c *checkpointParentDefinition) Restore(ctx context.Context, point RestorePoint) (Execution, error) {
	fixture, err := c.fixture.Restore(ctx, point)
	if err != nil {
		return nil, err
	}
	return &checkpointParentExecution{fixture: fixture, fastEntered: c.fastEntered}, nil
}

type checkpointParentExecution struct {
	fixture     Execution
	fastEntered <-chan struct{}
}

func (c *checkpointParentExecution) Snapshot() (ExecutionState, error) { return c.fixture.Snapshot() }

func (c *checkpointParentExecution) Step(ctx context.Context, turn Turn) (Transition, error) {
	if turn.Step > 1 {
		select {
		case <-ctx.Done():
			return Transition{}, ctx.Err()
		case <-c.fastEntered:
		}
	}
	return c.fixture.Step(ctx, turn)
}
