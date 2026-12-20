package run

import (
	"errors"
	"math"
	"testing"
)

func TestPendingStartReservesAnExitUntilRejectedOrTransferredToAChild(t *testing.T) {
	initial := integrityInitialLog(t)
	parent := initial.Entries[0].Record.(Started)
	parent.Budget.Messages = NewQuota(3)
	parent.Limits.MaxPendingMessages = 3
	initial.Entries[0].Record = parent
	key := controlValue(ParseChildKey("worker"))
	start := controlValue(NewChildStartEffect(ChildSpec{
		Key: key, ProgramRef: parent.Program, Input: parent.Input, Budget: Budget{Messages: NewQuota(0)},
	}))
	call := controlValue(NewDispatcherEffect(parent.Input, replaySameIdentity))
	unknown := EffectSettled{ID: EffectID{Process: initial.Root, Step: 1, Index: 1},
		Outcome: controlValue(NewSettlement(SettlementStatusUnknown, nullPayload)), At: parent.At}
	prepared := integrityAppend(initial, Stepped{Process: initial.Root, Step: 1,
		Transition: controlValue(Yield(0, []Effect{start, call})), At: parent.At}, unknown)
	state := controlValue(prepared.fold(nil))
	snapshot := controlValue(NewExecutionState("fixture", parent.Input))
	captured := Checkpoint{Processes: []ProcessCheckpoint{state.rootProcess.materialize(snapshot)}}
	cut := Log{Root: initial.Root, Entries: []Entry{{LSN: prepared.Head() + 1, Epoch: prepared.Epoch(), Record: captured}}}
	signal := func(name string) SignalAdmitted {
		input := controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID(name)), Payload: parent.Input}))
		return SignalAdmitted{Process: initial.Root, Signal: input, At: parent.At}
	}
	for name, log := range map[string]Log{"full": prepared, "restored": cut} {
		t.Run(name, func(t *testing.T) {
			if err := integrityAppend(log, signal("early")).Validate(); !errors.Is(err, ErrResourceLimitExceeded) {
				t.Fatalf("pending exit reservation lost: %v", err)
			}
			child := controlValue(initial.Root.Child(key))
			spawned := integrityAppend(log, Spawned{Process: child, Position: EffectPosition{Step: 1}, Program: parent.Program, At: parent.At})
			if err := spawned.Validate(); err != nil {
				t.Fatal(err)
			}
			if err := integrityAppend(spawned, signal("early")).Validate(); !errors.Is(err, ErrResourceLimitExceeded) {
				t.Fatalf("active child lost its exit reservation: %v", err)
			}
			rejected := controlValue(NewFailedSettlement(controlValue(NewFailure(FailureKindExternal, "test.rejected", "child rejected")), Payload{}))
			after := integrityAppend(log, EffectSettled{ID: EffectID{Process: initial.Root, Step: 1}, Outcome: rejected, At: parent.At},
				unknown, signal("free"))
			if err := after.Validate(); err != nil {
				t.Fatalf("rejected child did not release the exit reservation: %v", err)
			}
			if err := integrityAppend(after, signal("extra")).Validate(); !errors.Is(err, ErrResourceLimitExceeded) {
				t.Fatalf("unresolved call lost its completion reservation: %v", err)
			}
		})
	}
}

func TestLogUsageRetainsReapedWorkAndCountsOnlyDefiniteMessages(t *testing.T) {
	log := integrityInitialLog(t)
	parent := log.Entries[0].Record.(Started)
	key := controlValue(ParseChildKey("child"))
	child := Started{Process: controlValue(log.Root.Child(key)), Program: parent.Program, Input: parent.Input, At: parent.At}
	childStart := controlValue(NewChildStartEffect(ChildSpec{Key: key, ProgramRef: child.Program, Input: child.Input}))
	external := controlValue(NewDispatcherEffect(parent.Input, replayNever))
	externalID := EffectID{Process: log.Root, Step: 1, Index: 1}
	signal := SignalAdmitted{Process: log.Root, Signal: controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("input")), Payload: parent.Input})), At: parent.At}
	log = integrityAppend(log, signal,
		Stepped{Process: log.Root, Step: 1, Delivered: 1, Transition: controlValue(Yield(1, []Effect{childStart, external})), At: recordedNow()})
	state := controlValue(log.fold(nil))
	checkpoint := Checkpoint{Processes: []ProcessCheckpoint{state.rootProcess.materialize(controlValue(NewExecutionState("fixture", parent.Input)))}}
	checkpointIndex := len(log.Entries)
	log = integrityAppend(log, checkpoint, Spawned{Process: child.Process, Program: child.Program, Position: EffectPosition{Step: 1}, At: parent.At},
		EffectSettled{ID: externalID, Outcome: controlValue(NewSettlement(SettlementStatusUnknown, nullPayload)), At: parent.At})
	if got := controlValue(log.Usage()); got != (Usage{CommittedSteps: 1, PreparedEffects: 2, AcceptedMessages: 2}) {
		t.Fatalf("unknown outcome counted as a message: %+v", got)
	}
	settled := EffectSettled{ID: externalID, Outcome: controlValue(NewSettlement(SettlementStatusSucceeded, parent.Input)), At: parent.At}
	log = integrityAppend(log, settled,
		Stepped{Process: child.Process, Step: 1, Transition: controlValue(Complete(0, child.Input)), At: recordedNow()},
		Exited{Process: child.Process, Termination: Termination{output: child.Input}, At: child.At},
		Stepped{Process: log.Root, Step: 2, Delivered: 3, Transition: controlValue(Complete(3, parent.Input)), At: recordedNow()},
		Exited{Process: log.Root, Termination: Termination{output: parent.Input}, At: parent.At})
	assertUsageAtEveryCheckpoint(t, log)
	inspection := controlValue(log.Inspect())
	root, found := inspection.Process(log.Root)
	if !found || len(inspection.Processes) != 1 || root.Usage != (Usage{CommittedSteps: 2, PreparedEffects: 2, AcceptedMessages: 4}) {
		t.Fatalf("root accounting or reaping changed: %+v", inspection)
	}
	if got := controlValue(log.Usage()); got != (Usage{CommittedSteps: 3, PreparedEffects: 2, AcceptedMessages: 4}) {
		t.Fatalf("historical usage lost reaped work: %+v", got)
	}
	cut := Log{Root: log.Root, Entries: log.Entries[checkpointIndex:]}
	if err := cut.Validate(); err != nil {
		t.Fatalf("recovery cut is invalid: %v", err)
	}
	if got, err := cut.Usage(); !errors.Is(err, ErrInvalidLog) || got != (Usage{}) {
		t.Fatalf("recovery cut certified historical usage: %+v, %v", got, err)
	}
	if got, err := (Log{}).Usage(); !errors.Is(err, ErrInvalidLog) || got != (Usage{}) {
		t.Fatalf("invalid log certified usage: %+v, %v", got, err)
	}
	if got, err := integrityAppend(log, settled).Usage(); !errors.Is(err, ErrInvalidLog) || got != (Usage{}) {
		t.Fatalf("duplicate settlement certified usage: %+v, %v", got, err)
	}
	state = controlValue(log.fold(nil))
	before := state.rootProcess.usage()
	if _, err := state.apply(Entry{LSN: state.head + 1, Epoch: state.epoch, Record: settled}); !errors.Is(err, ErrInvalidLog) || state.rootProcess.usage() != before {
		t.Fatalf("rejected settlement advanced committed usage: %+v, %v", state.rootProcess.usage(), err)
	}
}

func TestCancellationBeforeFirstStepRetainsDiscardedSignal(t *testing.T) {
	log := integrityInitialLog(t)
	start := log.Entries[0].Record.(Started)
	signal := controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("early")), Payload: start.Input}))
	log = integrityAppend(log,
		SignalAdmitted{Process: log.Root, Signal: signal, At: start.At},
		ControlRequested{Process: log.Root, Kind: ControlCancel, Reason: "stop", At: start.At})
	assertUsageAtEveryCheckpoint(t, log)
	state := controlValue(log.fold(nil))
	checkpoint := controlValue(state.checkpoint())
	root := checkpoint.Processes[0]
	if root.Inbox.Len() != 0 || len(root.PriorReceipts) != 1 || root.PriorReceipts[0] != signal.receipt {
		t.Fatal("discarding the message lost its retry identity")
	}
}

func assertUsageAtEveryCheckpoint(t *testing.T, log Log) {
	t.Helper()
	charges := make(map[ProcessID]Usage)
	for i, entry := range log.Entries {
		if owner, charge := UsageFromRecord(entry.Record); owner.Valid() {
			charges[owner] = controlValue(charges[owner].add(charge))
		}
		if entry.Epoch == 0 {
			continue
		}
		prefix := Log{Root: log.Root, Entries: log.Entries[:i+1]}
		state := controlValue(prefix.fold(nil))
		var checkpoint Checkpoint
		for _, p := range state.rootProcess.orderedSubtree() {
			id := p.started.Process
			if got := p.usage(); got != charges[id] {
				t.Fatalf("record %d, process %v: live %+v, history %+v", entry.LSN, id, got, charges[id])
			}
			var snapshot ExecutionState
			if !p.terminal.Valid() {
				snapshot = controlValue(NewExecutionState("fixture", p.started.Input))
			}
			checkpoint.Processes = append(checkpoint.Processes, p.materialize(snapshot))
		}
		kind, body, err := EncodeRecord(checkpoint)
		if err != nil {
			t.Fatalf("record %d: %v", entry.LSN, err)
		}
		cut := Log{Root: log.Root, Entries: []Entry{{LSN: entry.LSN + 1, Epoch: entry.Epoch, Record: controlValue(DecodeRecord(kind, body))}}}
		view := controlValue(cut.Inspect())
		for _, process := range checkpoint.Processes {
			id := process.Started.Process
			if got, found := view.Process(id); !found || got.Usage != charges[id] {
				t.Fatalf("record %d, process %v: restored %+v, history %+v", entry.LSN, id, got.Usage, charges[id])
			}
		}
	}
}

func TestUsageRejectsAggregateOverflow(t *testing.T) {
	for _, amount := range []Usage{{CommittedSteps: math.MaxUint64}, {PreparedEffects: math.MaxUint64}, {AcceptedMessages: math.MaxUint64}} {
		if got, err := amount.add(Usage{}); err != nil || got != amount {
			t.Fatalf("exact counter limit rejected: %+v, %v", got, err)
		}
		if got, err := amount.add(Usage{CommittedSteps: 1, PreparedEffects: 1, AcceptedMessages: 1}); !errors.Is(err, ErrCounterExhausted) || got != (Usage{}) {
			t.Fatalf("usage overflow was not rejected: %+v, %v", got, err)
		}
	}
}
