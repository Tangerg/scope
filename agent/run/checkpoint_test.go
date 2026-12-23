package run

import (
	"context"
	"errors"
	"testing"
)

func TestCheckpointDescribesOneConnectedTree(t *testing.T) {
	log := integrityInitialLog(t)
	root := log.Entries[0].Record.(Started)
	member := func(path string) ProcessCheckpoint {
		started := root
		started.Process, started.Limits = must(ParseProcessID(path)), TreeLimits{}
		return ProcessCheckpoint{Started: started, SpawnLSN: 5}
	}
	top := ProcessCheckpoint{Started: root}
	child, grandchild := log.Root.String()+"/child", log.Root.String()+"/child/grandchild"
	for _, test := range []struct {
		name      string
		processes []ProcessCheckpoint
		admitted  bool
	}{
		{"connected", []ProcessCheckpoint{top, member(child), member(grandchild)}, true},
		{"no members", nil, false},
		{"no root", []ProcessCheckpoint{member(child)}, false},
		{"another tree", []ProcessCheckpoint{top, member("another-root/child")}, false},
		{"missing parent", []ProcessCheckpoint{top, member(grandchild)}, false},
		{"child before its parent", []ProcessCheckpoint{top, member(grandchild), member(child)}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			cut := Log{Root: log.Root, Entries: []Entry{{LSN: 20, Epoch: 1, Record: Checkpoint{Processes: test.processes}}}}
			if err := cut.Validate(); (err == nil) != test.admitted || err != nil && !errors.Is(err, ErrInvalidLog) {
				t.Fatalf("validation = %v", err)
			}
		})
	}
}

func TestCheckpointProgressOwnsTheNextStepIdentity(t *testing.T) {
	log := integrityInitialLog(t)
	started := log.Entries[0].Record.(Started)
	checkpoint := Checkpoint{Processes: []ProcessCheckpoint{{
		Started: started, State: must(NewExecutionState("fixture", started.Input)), Progress: ProcessProgress{CommittedSteps: 7},
	}}}
	state := must(checkpoint.tree(20, 1))
	process := state.rootProcess
	step := Stepped{Process: log.Root, Step: 8, Transition: must(Yield(nil, kernelWait())), At: recordedNow()}
	if _, err := state.fold(Entry{LSN: state.head + 1, Epoch: state.epoch, Record: step}); err != nil || process.progress.CommittedSteps != 8 {
		t.Fatalf("recovered usage did not own step admission: usage=%+v error=%v", process.usage(), err)
	}
}

func TestChildRetentionFollowsConsumptionAndTermination(t *testing.T) {
	log := integrityInitialLog(t)
	parent := log.Entries[0].Record.(Started)
	key := must(ParseChildKey("child"))
	child := Started{Process: must(log.Root.Child(key)), Program: parent.Program, Input: parent.Input, At: parent.At}
	spawn := must(NewChildStartEffect(ChildSpec{Key: key, Program: child.Program, Input: child.Input}))

	log = integrityAppend(log,
		Stepped{Process: log.Root, Step: 1, Transition: must(Continue(spawn)), At: parent.At},
		Spawned{Process: child.Process, Program: child.Program, Position: EffectPosition{Step: 1}, At: parent.At},
		Stepped{Process: child.Process, Step: 1, Transition: must(Complete(child.Input)), At: child.At})
	exit := Exited{Process: child.Process, Termination: Termination{output: child.Input}, At: child.At}
	after := integrityAppend(log, exit)
	complete := Stepped{Process: log.Root, Step: 2, Transition: must(Complete(parent.Input)), At: parent.At}
	unread := integrityAppend(after, Stepped{Process: log.Root, Step: 2, Transition: must(Continue()), At: parent.At})
	retained := must(unread.fold(nil))
	if retained.lookup(child.Process) == nil {
		t.Fatal("a Step that began before the exit retired the child")
	}
	captured := materialized(t, retained).Processes[0]
	if len(captured.Inbox.messages) != 1 || captured.Inbox.messages[0].(Exit).Child != child.Process {
		t.Fatal("retirement discarded a pending exit")
	}
	failure := NewFailureClassification(FailureKindExecution, "test.failure").Failure("rejected")
	for _, test := range []struct {
		name    string
		history Log
	}{
		{"consumed", integrityAppend(unread, Stepped{Process: log.Root, Step: 3, Messages: 1, Transition: must(Continue()), At: parent.At})},
		{"finished before exit", integrityAppend(log, complete, exit)},
		{"finished after exit", integrityAppend(after, complete)},
		{"execution rejected", integrityAppend(after, ExecutionFailed{Process: log.Root, Failure: failure, At: parent.At})},
		{"host canceled", integrityAppend(after, ControlRequested{Process: log.Root, Kind: ControlKindCancel, Reason: "stop", At: parent.At})},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := must(test.history.fold(nil))
			if state.lookup(child.Process) != nil {
				t.Fatal("the parent retained the finished child")
			}
			process := materialized(t, state).Processes[0]
			if !process.Inbox.empty() || len(process.ReapedChildren) != 1 || process.ReapedChildren[0].Key != key || process.ReapedChildren[0].SpawnLSN != 4 || state.rootProcess.usage().AcceptedMessages != 1 {
				t.Fatalf("retired child changed its messages or accounting: %+v", process)
			}
			checkCheckpoints(t, test.history)
		})
	}
}

func TestFailedParentCannotLeaveARunnableChildAtARecoverySegment(t *testing.T) {
	log := integrityInitialLog(t)
	root := log.Entries[0].Record.(Started)
	key := must(ParseChildKey("worker"))
	child := must(log.Root.Child(key))
	start := must(NewChildStartEffect(ChildSpec{Key: key, Program: root.Program, Input: root.Input}))
	failure := NewFailureClassification(FailureKindExecution, "test.failed").Failure("step failed")
	log = integrityAppend(log,
		Stepped{Process: log.Root, Step: 1, Transition: must(Yield([]Effect{start})), At: root.At},
		Spawned{Process: child, Program: root.Program, Position: EffectPosition{Step: 1}, At: root.At},
		ExecutionFailed{Process: log.Root, Failure: failure, At: root.At})
	childStep := Stepped{Process: child, Step: 1, Transition: must(Complete(root.Input)), At: root.At}
	if err := integrityAppend(log, childStep).Validate(); !errors.Is(err, ErrInvalidLog) {
		t.Fatalf("child advanced past failed parent: %v", err)
	}
	terminal := must(log.fold(nil)).lookup(child).terminal
	if terminal.Cause() != TerminationCauseParentCancellation {
		t.Fatalf("failure did not cancel the child: %+v", terminal)
	}
	checkCheckpoints(t, integrityAppend(log,
		Exited{Process: child, Termination: terminal, At: root.At}, Exited{Process: log.Root, Termination: Termination{failure: failure}, At: root.At}))
}

func TestExitOfAnUnretainedChildIsOnlyAMessage(t *testing.T) {
	store, exits := NewMemoryStore(), 0
	runtime := kernelRuntime(t, Config{Store: recoverySegmentStore{store}})
	definition := &boundaryDefinition{descriptor: kernelDescriptor(t, "test.exits"), step: func(_ context.Context, turn Turn) (Transition, error) {
		if read := len(turn.Inbox.Messages()); read != 0 {
			exits += read
			return Continue()
		}
		return Complete(must(EncodePayload(exits)))
	}}
	program := must(runtime.Build().Bind[int, int](BindingConfig{Definition: definition, Revision: "test"}))
	started := Started{Process: hostStartID().Root(), Program: program.Ref(), Input: must(EncodePayload(0)), Limits: DefaultTreeLimits(), At: recordedNow()}
	exit := Exit{Child: fixtureChild(started.Process, "child"), Termination: Termination{output: started.Input}}
	damaged := Checkpoint{Processes: []ProcessCheckpoint{{
		Started: started, State: must(NewExecutionState("test.boundary", 0)),
		Progress: ProcessProgress{CommittedSteps: 1}, Inbox: must(NewInbox(exit)),
	}}}
	if err := store.Append(t.Context(), must(NewBatch(started.Process, 0, 0, started, newActivation(), damaged))); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	handle := must(runtime.Recover(ctx, program, started.Process))
	if read := must(must(handle.Await(ctx)).Output()); read != 1 {
		t.Fatalf("the process read %d exits", read)
	}
}

func TestCheckpointKeepsTheYieldDeliveryBoundaryAcrossPause(t *testing.T) {
	initial := integrityInitialLog(t)
	start := initial.Entries[0].Record.(Started)
	signal := must(NewSignal(SignalConfig{ID: must(ParseSignalID("input")), Payload: start.Input}))
	offer := must(Yield(nil, kernelWait()))
	for _, sample := range []struct {
		name      string
		delivered int
		want      Status
	}{
		{"seen and left queued", 1, StatusWaiting},
		{"arrived during the step", 0, StatusRunning},
	} {
		t.Run(sample.name, func(t *testing.T) {
			log := integrityAppend(initial,
				SignalAdmitted{Process: initial.Root, Signal: signal, At: start.At},
				Stepped{Process: initial.Root, Step: 1, Signals: sample.delivered, Transition: offer, At: start.At},
				ControlRequested{Process: initial.Root, Kind: ControlKindPause, Reason: "snapshot", At: start.At})
			resume := ControlRequested{Process: log.Root, Kind: ControlKindResume, At: start.At}
			for _, base := range []Log{log, compacted(t, log)} {
				resumed := must(integrityAppend(base, resume).fold(nil)).rootProcess
				if resumed.status() != sample.want || len(resumed.inbox.signals) != 1 || len(resumed.pendingWaits()) != 1 {
					t.Fatalf("complete=%t: status=%v inbox=%d waits=%d", base.Complete(), resumed.status(), len(resumed.inbox.signals), len(resumed.pendingWaits()))
				}
			}
		})
	}
}
