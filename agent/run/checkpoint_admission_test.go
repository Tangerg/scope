package run

import (
	"errors"
	"math"
	"testing"
)

func TestCheckpointRejectsConflictingProcessFactsBeforeRecovery(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*ProcessCheckpoint)
	}{
		{"yield before any step", func(p *ProcessCheckpoint) {
			p.Yielded = true
		}},
		{"yield without a wake source", func(p *ProcessCheckpoint) {
			p.Progress.CommittedSteps = 1
			p.Yielded = true
		}},
		{"pause hides a withdrawn wait", func(p *ProcessCheckpoint) {
			p.Progress.CommittedSteps = 2
			p.Paused = true
			p.Yielded = true
			p.Waits = []WaitCheckpoint{{Wait: kernelWait()}}
		}},
		{"active offer without a yield or new input", func(p *ProcessCheckpoint) {
			p.Progress.CommittedSteps = 1
			p.Waits = []WaitCheckpoint{{Wait: kernelWait(), Pending: true}}
		}},
		{"duplicate wait", func(p *ProcessCheckpoint) {
			p.Yielded = true
			p.Progress.CommittedSteps = 1
			p.Waits = []WaitCheckpoint{{Wait: kernelWait(), Pending: true}, {Wait: kernelWait(), Pending: true}}
		}},
		{"prior input before consumption or termination", func(p *ProcessCheckpoint) {
			signal := controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("receipt")), Payload: p.Started.Input}))
			p.PriorReceipts = []SignalReceipt{signal.receipt}
		}},
		{"duplicate receipt", func(p *ProcessCheckpoint) {
			p.Progress.CommittedSteps = 1
			signal := controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("receipt")), Payload: p.Started.Input}))
			receipt := signal.receipt
			p.PriorReceipts = []SignalReceipt{receipt, receipt}
		}},
		{"answered wait", func(p *ProcessCheckpoint) {
			p.Progress.CommittedSteps = 1
			wait := kernelWait()
			p.Waits = []WaitCheckpoint{{Wait: wait, Pending: true}}
			signal := controlValue(answerSignal(wait.Key, controlValue(EncodePayload(42))))
			p.Inbox = controlValue(NewInbox(signal))
		}},
		{"two answers for one wait", func(p *ProcessCheckpoint) {
			p.Progress.CommittedSteps = 2
			for _, id := range []string{"first", "second"} {
				signal := controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID(id)), Wait: kernelWait().Key, Payload: p.Started.Input}))
				p.PriorReceipts = append(p.PriorReceipts, signal.receipt)
			}
		}},
		{"answer before the first declaration", func(p *ProcessCheckpoint) {
			signal := controlValue(answerSignal(kernelWait().Key, controlValue(EncodePayload(42))))
			p.PriorReceipts = []SignalReceipt{signal.receipt}
		}},
		{"answer outside its original schema", func(p *ProcessCheckpoint) {
			p.Progress.CommittedSteps = 1
			wait := kernelWait()
			signal := controlValue(answerSignal(wait.Key, controlValue(EncodePayload("not an integer"))))
			p.Waits = []WaitCheckpoint{{Wait: wait}}
			p.Inbox = controlValue(NewInbox(signal))
		}},
		{"answer outside its original size bound", func(p *ProcessCheckpoint) {
			p.Progress.CommittedSteps = 1
			wait := kernelWait()
			wait.MaxAnswerBytes = 1
			signal := controlValue(answerSignal(wait.Key, controlValue(EncodePayload(42))))
			p.Waits = []WaitCheckpoint{{Wait: wait}}
			p.Inbox = controlValue(NewInbox(signal))
		}},
		{"queued signal repeated as a prior receipt", func(p *ProcessCheckpoint) {
			p.Progress.CommittedSteps = 1
			signal := controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("receipt")), Payload: p.Started.Input}))
			p.Inbox = controlValue(NewInbox(signal))
			p.PriorReceipts = []SignalReceipt{signal.receipt}
		}},
		{"queued signal conflicts with a prior receipt", func(p *ProcessCheckpoint) {
			p.Progress.CommittedSteps = 1
			signal := controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("receipt")), Payload: p.Started.Input}))
			p.PriorReceipts = []SignalReceipt{signal.receipt}
			signal = controlValue(NewSignal(SignalConfig{ID: signal.ID(), Wait: signal.Wait(), Payload: controlValue(EncodePayload("different"))}))
			p.Inbox = controlValue(NewInbox(signal))
		}},
		{"duplicate inbox signal", func(p *ProcessCheckpoint) {
			signal := controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("receipt")), Payload: p.Started.Input}))
			p.Inbox = controlValue(NewInbox(signal, signal))
		}},
		{"foreign completion owner", func(p *ProcessCheckpoint) {
			pending := checkpointPending(p)
			p.Progress.CompletedEffects = 1
			foreign := controlValue(ParseProcessID("foreign"))
			p.Inbox = controlValue(NewInbox(Completion{Effect: pending.Position.ID(foreign), Outcome: controlValue(NewSettlement(SettlementStatusSucceeded, controlValue(ParsePayload([]byte(`null`)))))}))
		}},
		{"duplicate inbox completion", func(p *ProcessCheckpoint) {
			pending := checkpointPending(p)
			p.Progress.CompletedEffects = 2
			completion := Completion{Effect: pending.Position.ID(p.Started.Process), Outcome: controlValue(NewSettlement(SettlementStatusSucceeded, controlValue(ParsePayload([]byte(`null`)))))}
			p.Inbox = controlValue(NewInbox(completion, completion))
		}},
		{"foreign exit owner", func(p *ProcessCheckpoint) {
			p.Inbox = controlValue(NewInbox(Exit{Child: controlValue(ParseProcessID("foreign/child")), Termination: Termination{output: p.Started.Input}}))
		}},
		{"foreign rejection owner", func(p *ProcessCheckpoint) {
			p.Progress = ProcessProgress{CommittedSteps: 1, CompletedEffects: 1}
			p.Inbox = controlValue(NewInbox(checkpointRejection(controlValue(ParseProcessID("foreign/child")))))
		}},
		{"duplicate rejection", func(p *ProcessCheckpoint) {
			p.Progress = ProcessProgress{CommittedSteps: 1, CompletedEffects: 2}
			rejection := checkpointRejection(controlValue(p.Started.Process.Child(controlValue(ParseChildKey("child")))))
			p.Inbox = controlValue(NewInbox(rejection, rejection))
		}},
		{"rejection without a settled start", func(p *ProcessCheckpoint) {
			p.Progress.CommittedSteps = 1
			p.Inbox = controlValue(NewInbox(checkpointRejection(controlValue(p.Started.Process.Child(controlValue(ParseChildKey("child")))))))
		}},
		{"pending start of a rejected child", func(p *ProcessCheckpoint) {
			p.Progress = ProcessProgress{CommittedSteps: 2, CompletedEffects: 1}
			p.Pending = []PendingCheckpoint{checkpointStart(p, 0)}
			p.Inbox = controlValue(NewInbox(checkpointRejection(controlValue(p.Started.Process.Child(controlValue(ParseChildKey("child")))))))
		}},
		{"pending start of a reaped child", func(p *ProcessCheckpoint) {
			p.Progress = ProcessProgress{CommittedSteps: 2, CompletedEffects: 1}
			p.Pending = []PendingCheckpoint{checkpointStart(p, 0)}
			p.ReapedChildren = []ReapedChild{{Key: controlValue(ParseChildKey("child")), SpawnLSN: 5}}
		}},
		{"two pending starts of one child", func(p *ProcessCheckpoint) {
			p.Progress.CommittedSteps = 1
			p.Pending = []PendingCheckpoint{checkpointStart(p, 0), checkpointStart(p, 1)}
		}},
		{"pending without a declaration", func(p *ProcessCheckpoint) { p.Pending = []PendingCheckpoint{{}} }},
		{"future effect step", func(p *ProcessCheckpoint) {
			pending := checkpointPending(p)
			pending.Position.Step++
			p.Pending = []PendingCheckpoint{pending}
		}},
		{"duplicate pending effect", func(p *ProcessCheckpoint) {
			pending := checkpointPending(p)
			p.Pending = []PendingCheckpoint{pending, pending}
		}},
		{"successful settlement pending", func(p *ProcessCheckpoint) {
			pending := checkpointPending(p)
			pending.Outcome = controlValue(NewSettlement(SettlementStatusSucceeded, nullPayload))
			p.Pending = []PendingCheckpoint{pending}
		}},
		{"ungranted effect capability", func(p *ProcessCheckpoint) {
			pending := checkpointPending(p)
			policy := EffectPolicy{Replay: ReplayPolicyNever, RequiredCapabilities: controlValue(NewCapabilitySet(controlValue(ParseCapability("test.external"))))}
			pending.Effect = controlValue(NewDispatcherEffect(pending.Effect.Payload(), policy))
			p.Pending = []PendingCheckpoint{pending}
		}},
		{"pending completion", func(p *ProcessCheckpoint) {
			pending := checkpointPending(p)
			p.Progress.CompletedEffects = 1
			p.Pending = []PendingCheckpoint{pending}
			p.Inbox = controlValue(NewInbox(Completion{Effect: pending.Position.ID(p.Started.Process), Outcome: controlValue(NewSettlement(SettlementStatusSucceeded, controlValue(ParsePayload([]byte(`null`)))))}))
		}},
		{"completion without a settled effect", func(p *ProcessCheckpoint) {
			pending := checkpointPending(p)
			p.Inbox = controlValue(NewInbox(Completion{Effect: pending.Position.ID(p.Started.Process), Outcome: controlValue(NewSettlement(SettlementStatusSucceeded, nullPayload))}))
		}},
		{"pending before the first step", func(p *ProcessCheckpoint) {
			p.Pending = []PendingCheckpoint{checkpointPending(p)}
			p.Progress.CommittedSteps = 0
		}},
		{"overflow after a signal", func(p *ProcessCheckpoint) {
			p.Progress = ProcessProgress{CommittedSteps: 1, CompletedEffects: math.MaxUint64}
			signal := controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("late")), Payload: p.Started.Input}))
			p.Inbox = controlValue(NewInbox(signal))
		}},
		{"overflow after a reservation", func(p *ProcessCheckpoint) {
			p.Pending = []PendingCheckpoint{checkpointPending(p)}
			p.Progress.CompletedEffects = math.MaxUint64
		}},
		{"used step exceeds grant", func(p *ProcessCheckpoint) {
			p.Started.Budget.Steps = NewQuota(1)
			p.Progress.CommittedSteps = 2
		}},
		{"unlimited reaped grant below a finite parent", func(p *ProcessCheckpoint) {
			p.Started.Budget.Steps = NewQuota(5)
			p.Progress = ProcessProgress{CommittedSteps: 1, CompletedEffects: 1}
			p.ReapedChildren = []ReapedChild{{Key: controlValue(ParseChildKey("past")), SpawnLSN: 5}}
		}},
		{"inbox exceeds admission capacity", func(p *ProcessCheckpoint) {
			p.Started.Limits.MaxPendingMessages = 1
			var messages []Message
			for _, id := range []string{"first", "second"} {
				signal := controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID(id)), Payload: p.Started.Input}))
				messages = append(messages, signal)
			}
			p.Inbox = controlValue(NewInbox(messages...))
		}},
		{"terminal wait", func(p *ProcessCheckpoint) {
			p.Progress.CommittedSteps = 1
			p.Terminal = Termination{cause: TerminationCauseHostCancellation, reason: "canceled"}
			p.Waits = []WaitCheckpoint{{Wait: kernelWait(), Pending: true}}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			log := integrityInitialLog(t)
			started := log.Entries[0].Record.(Started)
			process := ProcessCheckpoint{Started: started}
			test.change(&process)
			if !process.Terminal.Valid() && process.Progress.CommittedSteps != 0 {
				process.State = controlValue(NewExecutionState("fixture", started.Input))
			}
			checkpoint := Checkpoint{Processes: []ProcessCheckpoint{process}}
			assertCheckpointRejected(t, log.Root, checkpoint)
		})
	}
}

func TestCheckpointHoldsStateExactlyForALiveProcessThatHasStepped(t *testing.T) {
	log := integrityInitialLog(t)
	started := log.Entries[0].Record.(Started)
	state := controlValue(NewExecutionState("fixture", started.Input))
	terminal := Termination{output: started.Input}
	for _, test := range []struct {
		name     string
		process  ProcessCheckpoint
		admitted bool
	}{
		{"unstarted", ProcessCheckpoint{}, true},
		{"unstarted with state", ProcessCheckpoint{State: state}, false},
		{"stepped", ProcessCheckpoint{State: state, Progress: ProcessProgress{CommittedSteps: 1}}, true},
		{"stepped without state", ProcessCheckpoint{Progress: ProcessProgress{CommittedSteps: 1}}, false},
		{"ended", ProcessCheckpoint{Terminal: terminal, Progress: ProcessProgress{CommittedSteps: 1}}, true},
		{"ended with state", ProcessCheckpoint{State: state, Terminal: terminal, Progress: ProcessProgress{CommittedSteps: 1}}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.process.Started = started
			checkpoint := Checkpoint{Processes: []ProcessCheckpoint{test.process}}
			if !test.admitted {
				assertCheckpointRejected(t, log.Root, checkpoint)
				return
			}
			if err := (Log{Root: log.Root, Entries: []Entry{{LSN: 20, Epoch: 1, Record: checkpoint}}}).Validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCheckpointAnswerAdmissionLeavesTheBorrowedInboxUnchanged(t *testing.T) {
	log := integrityInitialLog(t)
	start := log.Entries[0].Record.(Started)
	wait := kernelWait()
	answer := controlValue(answerSignal(wait.Key, controlValue(EncodePayload(42))))
	source := Checkpoint{Processes: []ProcessCheckpoint{{
		Started:  start,
		State:    controlValue(NewExecutionState("fixture", start.Input)),
		Progress: ProcessProgress{CommittedSteps: 1},
		Waits:    []WaitCheckpoint{{Wait: wait}},
		Inbox:    controlValue(NewInbox(answer)),
	}}}
	batch := controlValue(NewBatch(log.Root, 1, 4, source))
	admitted := batch.Entries()[0].Record.(Checkpoint)
	if source.Processes[0].Inbox.At(0).(Signal).Payload().checked.Value().Valid() {
		t.Fatal("admission changed the borrowed checkpoint")
	}
	if !admitted.Processes[0].Inbox.At(0).(Signal).Payload().checked.Value().Equal(wait.AnswerSchema) {
		t.Fatal("batch lost the answer's schema proof")
	}
	admitted.Processes[0].Waits[0].Wait.MaxAnswerBytes = 1
	if _, err := NewBatch(log.Root, 1, 4, admitted); !errors.Is(err, ErrInvalidLog) {
		t.Fatalf("schema proof bypassed the new answer size bound: %v", err)
	}
}

func TestCheckpointRetainsExactlyOneMatchingExitUntilItsParentConsumesIt(t *testing.T) {
	log := integrityInitialLog(t)
	parent := log.Entries[0].Record.(Started)
	// The one available inbox slot already holds the exit. Restoring the
	// child must not reserve another slot for that same exit.
	parent.Limits.MaxPendingMessages = 1
	key := controlValue(ParseChildKey("child"))
	child := parent
	child.Process, child.Limits = controlValue(parent.Process.Child(key)), TreeLimits{}
	terminal := Termination{output: child.Input}
	exit := Exit{Child: child.Process, Termination: terminal}
	checkpoint := Checkpoint{Processes: []ProcessCheckpoint{
		{Started: parent, State: controlValue(NewExecutionState("fixture", parent.Input)),
			Inbox: controlValue(NewInbox(exit)), Progress: ProcessProgress{CommittedSteps: 1, CompletedEffects: 1}},
		{Started: child, SpawnLSN: 5, Terminal: terminal, ExitedAt: child.At},
	}}
	cut := Log{Root: log.Root, Entries: []Entry{{LSN: 20, Epoch: 1, Record: checkpoint}}}
	if err := cut.Validate(); err != nil {
		t.Fatalf("matching retained exit rejected: %v", err)
	}
	for _, test := range []struct {
		name   string
		change func(*Checkpoint)
	}{
		{"delivered exit cannot wake another step", func(c *Checkpoint) {
			c.Processes[0].Yielded = true
		}},
		{"missing exit", func(c *Checkpoint) {
			c.Processes[0].Inbox = Inbox{}
		}},
		{"terminal parent still retains an exit", func(c *Checkpoint) {
			c.Processes[0].Terminal = terminal
			c.Processes[0].State = ExecutionState{}
		}},
		{"duplicate exit", func(c *Checkpoint) {
			c.Processes[0].Inbox = controlValue(NewInbox(exit, exit))
		}},
		{"changed termination", func(c *Checkpoint) {
			c.Processes[0].Inbox = controlValue(NewInbox(Exit{Child: child.Process, Termination: Termination{output: controlValue(EncodePayload("changed"))}}))
		}},
		{"exited child still owns an effect", func(c *Checkpoint) {
			pending := checkpointPending(&c.Processes[1])
			c.Processes[1].Pending = []PendingCheckpoint{pending}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			changed := checkpoint.clone()
			test.change(&changed)
			assertCheckpointRejected(t, log.Root, changed)
		})
	}
}

func checkpointPending(p *ProcessCheckpoint) PendingCheckpoint {
	p.Progress.CommittedSteps = 1
	return PendingCheckpoint{Position: EffectPosition{Step: 1}, Effect: controlValue(NewDispatcherEffect(nullPayload, replayNever))}
}

func checkpointStart(p *ProcessCheckpoint, index uint32) PendingCheckpoint {
	spec := ChildSpec{Key: controlValue(ParseChildKey("child")), ProgramRef: p.Started.Program, Input: p.Started.Input}
	return PendingCheckpoint{Position: EffectPosition{Step: 1, Index: index}, Effect: controlValue(NewChildStartEffect(spec))}
}

func checkpointRejection(child ProcessID) Rejection {
	return Rejection{Child: child, Failure: NewFailureClassification(FailureKindExternal, "test.rejected").Failure("child rejected")}
}

func assertCheckpointRejected(t *testing.T, root ProcessID, checkpoint Checkpoint) {
	t.Helper()
	cut := Log{Root: root, Entries: []Entry{{LSN: 20, Epoch: 1, Record: checkpoint}}}
	if err := cut.Validate(); !errors.Is(err, ErrInvalidLog) {
		t.Fatalf("invalid checkpoint admitted: %v", err)
	}
	store := &integrityStore{log: cut}
	runtime, program := integrityRuntime(t, store)
	if _, err := runtime.Recover(t.Context(), program, root); !errors.Is(err, ErrInvalidLog) || store.appends != 0 {
		t.Fatalf("invalid checkpoint reached writer acquisition: error=%v appends=%d", err, store.appends)
	}
}

func TestCheckpointRejectsConflictingTreeFacts(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*Checkpoint)
	}{
		{"unordered members", func(c *Checkpoint) { c.Processes[0], c.Processes[1] = c.Processes[1], c.Processes[0] }},
		{"too many started processes", func(c *Checkpoint) { c.Processes[0].Started.Limits.MaxTreeProcesses = NewQuota(1) }},
		{"claimed start beyond checkpoint", func(c *Checkpoint) { c.Processes[1].SpawnLSN = 20 }},
		{"root claims a parent spawn", func(c *Checkpoint) { c.Processes[0].SpawnLSN = 5 }},
		{"child has no spawn", func(c *Checkpoint) { c.Processes[1].SpawnLSN = 0 }},
		{"orphaned child", func(c *Checkpoint) {
			c.Processes[1].Started.Process = controlValue(c.Processes[1].Started.Process.Child(controlValue(ParseChildKey("orphan"))))
		}},
		{"resident and reaped siblings claim the same start", func(c *Checkpoint) {
			c.Processes[0].Progress = ProcessProgress{CommittedSteps: 1, CompletedEffects: 2}
			c.Processes[0].ReapedChildren = []ReapedChild{{Key: controlValue(ParseChildKey("sibling")), SpawnLSN: c.Processes[1].SpawnLSN}}
		}},
		{"unaccounted child start", func(c *Checkpoint) {
			c.Processes[0].ReapedChildren = []ReapedChild{{Key: controlValue(ParseChildKey("reaped")), SpawnLSN: 7}}
		}},
		{"child capability exceeds parent", func(c *Checkpoint) {
			c.Processes[1].Started.Capabilities = controlValue(NewCapabilitySet(controlValue(ParseCapability("test.external"))))
		}},
		{"unlimited child below finite grant", func(c *Checkpoint) { c.Processes[0].Started.Budget.Steps = NewQuota(5) }},
		{"retained grant and usage exceed parent", func(c *Checkpoint) {
			c.Processes[0].Started.Budget.Steps, c.Processes[1].Started.Budget.Steps = NewQuota(2), NewQuota(2)
		}},
		{"retained child also reaped", func(c *Checkpoint) {
			c.Processes[0].Progress = ProcessProgress{CommittedSteps: 1, CompletedEffects: 2}
			c.Processes[0].ReapedChildren = []ReapedChild{{Key: controlValue(ParseChildKey("child")), SpawnLSN: 7}}
		}},
		{"reaped descendants exceed record positions", func(c *Checkpoint) {
			c.Processes = c.Processes[:1]
			c.Processes[0].ReapedChildren = []ReapedChild{{Key: controlValue(ParseChildKey("child")), SpawnLSN: 5, Descendants: ^uint64(0)}}
		}},
		{"reaped descendants exceed depth", func(c *Checkpoint) {
			c.Processes = c.Processes[:1]
			c.Processes[0].Started.Limits.MaxDepth = 1
			c.Processes[0].ReapedChildren = []ReapedChild{{Key: controlValue(ParseChildKey("child")), SpawnLSN: 5, Descendants: 1}}
		}},
		{"exit for a live child", func(c *Checkpoint) {
			c.Processes[0].Inbox = controlValue(NewInbox(Exit{Child: c.Processes[1].Started.Process, Termination: Termination{output: c.Processes[1].Started.Input}}))
		}},
		{"exited child lacks its parent message", func(c *Checkpoint) {
			child := &c.Processes[1]
			child.Terminal = Termination{output: child.Started.Input}
			child.ExitedAt = child.Started.At
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			log := integrityInitialLog(t)
			parent := log.Entries[0].Record.(Started)
			key := controlValue(ParseChildKey("child"))
			child := parent
			child.Process, child.Limits = controlValue(parent.Process.Child(key)), TreeLimits{}
			checkpoint := Checkpoint{Processes: []ProcessCheckpoint{
				{Started: parent, State: controlValue(NewExecutionState("fixture", parent.Input)), Progress: ProcessProgress{CommittedSteps: 1, CompletedEffects: 1}},
				{Started: child, SpawnLSN: 5},
			}}
			if err := (Log{Root: log.Root, Entries: []Entry{{LSN: 20, Epoch: 1, Record: checkpoint}}}).Validate(); err != nil {
				t.Fatalf("valid checkpoint baseline: %v", err)
			}
			test.change(&checkpoint)
			assertCheckpointRejected(t, log.Root, checkpoint)
		})
	}
}

func TestCheckpointProgressOwnsTheNextStepIdentity(t *testing.T) {
	log := integrityInitialLog(t)
	started := log.Entries[0].Record.(Started)
	checkpoint := Checkpoint{Processes: []ProcessCheckpoint{{
		Started: started, State: controlValue(NewExecutionState("fixture", started.Input)), Progress: ProcessProgress{CommittedSteps: 7},
	}}}
	state := controlValue(checkpoint.tree(20, 1))
	process := state.rootProcess
	step := Stepped{Process: log.Root, Step: 8, Transition: controlValue(Yield(0, nil, kernelWait())), At: recordedNow()}
	if _, err := state.apply(Entry{LSN: state.head + 1, Epoch: state.epoch, Record: step}); err != nil || process.progress.CommittedSteps != 8 {
		t.Fatalf("recovered usage did not own step admission: usage=%+v error=%v", process.usage(), err)
	}
}

func TestChildRetentionFollowsConsumptionAndTermination(t *testing.T) {
	log := integrityInitialLog(t)
	parent := log.Entries[0].Record.(Started)
	key := controlValue(ParseChildKey("child"))
	child := Started{Process: controlValue(log.Root.Child(key)), Program: parent.Program, Input: parent.Input, At: parent.At}
	spawn := controlValue(NewChildStartEffect(ChildSpec{Key: key, ProgramRef: child.Program, Input: child.Input}))

	log = integrityAppend(log,
		Stepped{Process: log.Root, Step: 1, Transition: controlValue(Continue(0, spawn)), At: parent.At},
		Spawned{Process: child.Process, Program: child.Program, Position: EffectPosition{Step: 1}, At: parent.At},
		Stepped{Process: child.Process, Step: 1, Transition: controlValue(Complete(0, child.Input)), At: child.At})
	exit := Exited{Process: child.Process, Termination: Termination{output: child.Input}, At: child.At}
	after := integrityAppend(log, exit)
	complete := Stepped{Process: log.Root, Step: 2, Transition: controlValue(Complete(0, parent.Input)), At: parent.At}
	seen := integrityAppend(after, Stepped{Process: log.Root, Step: 2, Delivered: 1, Transition: controlValue(Continue(0)), At: parent.At})
	checkpoint := controlValue(seen.fold(nil))
	if checkpoint.lookup(child.Process) == nil {
		t.Fatal("a Step that left the exit unread retired the child")
	}
	captured := checkpoint.rootProcess.materialize(controlValue(NewExecutionState("fixture", parent.Input)))
	if captured.Inbox.Len() != 1 || captured.Inbox.At(0).(Exit).Child != child.Process {
		t.Fatal("retirement discarded a pending exit")
	}
	failure := NewFailureClassification(FailureKindExecution, "test.failure").Failure("rejected")
	for _, test := range []struct {
		name    string
		history Log
	}{
		{"consumed", integrityAppend(seen, Stepped{Process: log.Root, Step: 3, Delivered: 1, Transition: controlValue(Continue(1)), At: parent.At})},
		{"finished before exit", integrityAppend(log, complete, exit)},
		{"finished after exit", integrityAppend(after, complete)},
		{"execution rejected", integrityAppend(after, ExecutionFailed{Process: log.Root, Failure: failure, At: parent.At})},
		{"host canceled", integrityAppend(after, ControlRequested{Process: log.Root, Kind: ControlCancel, Reason: "stop", At: parent.At})},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := controlValue(test.history.fold(nil))
			if state.lookup(child.Process) != nil {
				t.Fatal("the parent retained the finished child")
			}
			var snapshot ExecutionState
			if !state.rootProcess.terminal.Valid() {
				snapshot = controlValue(NewExecutionState("fixture", parent.Input))
			}
			process := state.rootProcess.materialize(snapshot)
			if process.Inbox.Len() != 0 || len(process.ReapedChildren) != 1 || process.ReapedChildren[0].Key != key || process.ReapedChildren[0].SpawnLSN != 4 || state.rootProcess.usage().AcceptedMessages != 1 {
				t.Fatalf("retired child changed its messages or accounting: %+v", process)
			}
			cut := Log{Root: log.Root, Entries: []Entry{{LSN: test.history.Head() + 1, Epoch: test.history.Epoch(), Record: Checkpoint{Processes: []ProcessCheckpoint{process}}}}}
			if err := cut.Validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestFailedParentCannotLeaveARunnableChildAtARecoveryCut(t *testing.T) {
	log := integrityInitialLog(t)
	root := log.Entries[0].Record.(Started)
	key := controlValue(ParseChildKey("worker"))
	child := controlValue(log.Root.Child(key))
	start := controlValue(NewChildStartEffect(ChildSpec{Key: key, ProgramRef: root.Program, Input: root.Input}))
	failure := NewFailureClassification(FailureKindExecution, "test.failed").Failure("step failed")
	log = integrityAppend(log,
		Stepped{Process: log.Root, Step: 1, Transition: controlValue(Yield(0, []Effect{start})), At: root.At},
		Spawned{Process: child, Program: root.Program, Position: EffectPosition{Step: 1}, At: root.At},
		ExecutionFailed{Process: log.Root, Failure: failure, At: root.At})
	childStep := Stepped{Process: child, Step: 1, Transition: controlValue(Complete(0, root.Input)), At: root.At}
	if err := integrityAppend(log, childStep).Validate(); !errors.Is(err, ErrInvalidLog) {
		t.Fatalf("child advanced past failed parent: %v", err)
	}
	state := controlValue(log.fold(nil))
	captured := controlValue(state.checkpoint())
	worker := &captured.Processes[1]
	if !worker.Terminal.Valid() || worker.Terminal.Cause() != TerminationCauseParentCancellation {
		t.Fatalf("failure did not cancel the child: %+v", worker.Terminal)
	}
	cut := Log{Root: log.Root, Entries: []Entry{{LSN: log.Head() + 1, Epoch: log.Epoch(), Record: captured}}}
	if err := integrityAppend(cut, Exited{Process: child, Termination: worker.Terminal, At: root.At}, Exited{Process: log.Root, Termination: Termination{failure: failure}, At: root.At}).Validate(); err != nil {
		t.Fatal(err)
	}
	worker.Terminal = Termination{}
	worker.State = controlValue(NewExecutionState("fixture", root.Input))
	if err := cut.Validate(); !errors.Is(err, ErrInvalidLog) {
		t.Fatalf("runnable child restored below failed parent: %v", err)
	}
}

func TestCheckpointKeepsTheYieldDeliveryBoundaryAcrossPause(t *testing.T) {
	initial := integrityInitialLog(t)
	start := initial.Entries[0].Record.(Started)
	signal := controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("input")), Payload: start.Input}))
	offer := controlValue(Yield(0, nil, kernelWait()))
	for _, sample := range []struct {
		name      string
		delivered uint32
		want      Status
	}{
		{"seen but unconsumed", 1, StatusWaiting},
		{"arrived during the step", 0, StatusRunning},
	} {
		t.Run(sample.name, func(t *testing.T) {
			log := integrityAppend(initial,
				SignalAdmitted{Process: initial.Root, Signal: signal, At: start.At},
				Stepped{Process: initial.Root, Step: 1, Delivered: sample.delivered, Transition: offer, At: start.At},
				ControlRequested{Process: initial.Root, Kind: ControlPause, Reason: "snapshot", At: start.At})
			process := controlValue(log.fold(nil)).rootProcess
			cut := Checkpoint{Processes: []ProcessCheckpoint{process.materialize(controlValue(NewExecutionState("fixture", 0)))}}
			kind, data, err := EncodeRecord(cut)
			if err != nil {
				t.Fatal(err)
			}
			restored := Log{Root: log.Root, Entries: []Entry{{LSN: log.Head() + 1, Epoch: log.Epoch(), Record: controlValue(DecodeRecord(kind, data))}}}
			resume := ControlRequested{Process: log.Root, Kind: ControlResume, At: start.At}
			for _, base := range []Log{log, restored} {
				resumed := controlValue(integrityAppend(base, resume).fold(nil)).rootProcess
				if resumed.status() != sample.want || resumed.inbox().Len() != 1 || len(resumed.pendingWaits()) != 1 {
					t.Fatalf("complete=%t: status=%v inbox=%d waits=%d", base.Complete(), resumed.status(), resumed.inbox().Len(), len(resumed.pendingWaits()))
				}
			}
		})
	}
}
