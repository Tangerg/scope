package run

import (
	"errors"
	"testing"
)

func TestCheckpointRejectsConflictingProcessFactsBeforeRecovery(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*ProcessCheckpoint)
	}{
		{"duplicate wait", func(p *ProcessCheckpoint) {
			p.Waits = []WaitCheckpoint{{Wait: kernelWait(), Pending: true}, {Wait: kernelWait(), Pending: true}}
		}},
		{"duplicate receipt", func(p *ProcessCheckpoint) {
			signal := Signal{ID: controlValue(ParseSignalID("receipt")), Payload: p.Started.Input}
			receipt := controlValue(signal.receipt())
			p.Receipts = []SignalReceipt{receipt, receipt}
			p.Usage.AcceptedMessages = 2
		}},
		{"answered wait", func(p *ProcessCheckpoint) {
			wait := kernelWait()
			p.Waits = []WaitCheckpoint{{Wait: wait, Pending: true}}
			signal := Signal{ID: controlValue(ParseSignalID("receipt")), Wait: wait.Key, Payload: p.Started.Input}
			p.Receipts = []SignalReceipt{controlValue(signal.receipt())}
			p.Usage.AcceptedMessages = 1
		}},
		{"two answers for one wait", func(p *ProcessCheckpoint) {
			p.Waits = []WaitCheckpoint{{Wait: kernelWait()}}
			for _, id := range []string{"first", "second"} {
				signal := Signal{ID: controlValue(ParseSignalID(id)), Wait: kernelWait().Key, Payload: p.Started.Input}
				p.Receipts = append(p.Receipts, controlValue(signal.receipt()))
			}
			p.Usage.AcceptedMessages = 2
		}},
		{"answer without its original contract", func(p *ProcessCheckpoint) {
			signal := answerSignal(kernelWait().Key, controlValue(EncodePayload(42)))
			p.Receipts, p.Usage.AcceptedMessages = []SignalReceipt{controlValue(signal.receipt())}, 1
		}},
		{"answer outside its original schema", func(p *ProcessCheckpoint) {
			wait := kernelWait()
			signal := answerSignal(wait.Key, controlValue(EncodePayload("not an integer")))
			p.Waits = []WaitCheckpoint{{Wait: wait}}
			p.Receipts, p.Inbox, p.Usage.AcceptedMessages = []SignalReceipt{controlValue(signal.receipt())}, Inbox{signal}, 1
		}},
		{"answer outside its original size bound", func(p *ProcessCheckpoint) {
			wait := kernelWait()
			wait.MaxAnswerBytes = 1
			signal := answerSignal(wait.Key, controlValue(EncodePayload(42)))
			p.Waits = []WaitCheckpoint{{Wait: wait}}
			p.Receipts, p.Inbox, p.Usage.AcceptedMessages = []SignalReceipt{controlValue(signal.receipt())}, Inbox{signal}, 1
		}},
		{"signal without receipt", func(p *ProcessCheckpoint) {
			p.Inbox = Inbox{Signal{ID: controlValue(ParseSignalID("receipt")), Payload: p.Started.Input}}
			p.Usage.AcceptedMessages = 1
		}},
		{"signal disagrees with receipt", func(p *ProcessCheckpoint) {
			signal := Signal{ID: controlValue(ParseSignalID("receipt")), Payload: p.Started.Input}
			p.Receipts = []SignalReceipt{controlValue(signal.receipt())}
			signal.Payload = controlValue(EncodePayload("different"))
			p.Inbox, p.Usage.AcceptedMessages = Inbox{signal}, 1
		}},
		{"duplicate inbox signal", func(p *ProcessCheckpoint) {
			signal := Signal{ID: controlValue(ParseSignalID("receipt")), Payload: p.Started.Input}
			p.Receipts = []SignalReceipt{controlValue(signal.receipt())}
			p.Inbox, p.Usage.AcceptedMessages = Inbox{signal, signal}, 2
		}},
		{"foreign completion owner", func(p *ProcessCheckpoint) {
			pending := checkpointPending(p)
			pending.Intent.ID.Process = controlValue(ParseProcessID("foreign"))
			p.Inbox = Inbox{Completion{Effect: pending.Intent.ID, Outcome: controlValue(NewSettlement(SettlementStatusSucceeded, controlValue(ParsePayload([]byte(`null`)))))}}
			p.Usage.AcceptedMessages = 1
		}},
		{"duplicate inbox completion", func(p *ProcessCheckpoint) {
			pending := checkpointPending(p)
			completion := Completion{Effect: pending.Intent.ID, Outcome: controlValue(NewSettlement(SettlementStatusSucceeded, controlValue(ParsePayload([]byte(`null`)))))}
			p.Inbox, p.Usage.AcceptedMessages = Inbox{completion, completion}, 2
		}},
		{"foreign exit owner", func(p *ProcessCheckpoint) {
			p.Inbox = Inbox{Exit{Child: controlValue(ParseProcessID("foreign/child")), Termination: Termination{output: p.Started.Input}}}
			p.Usage.AcceptedMessages = 1
		}},
		{"missing inbox message", func(p *ProcessCheckpoint) { p.Inbox, p.Usage.AcceptedMessages = Inbox{nil}, 1 }},
		{"pending without intent", func(p *ProcessCheckpoint) { p.Pending = []PendingCheckpoint{{}} }},
		{"foreign pending owner", func(p *ProcessCheckpoint) {
			pending := checkpointPending(p)
			pending.Intent.ID.Process = controlValue(ParseProcessID("foreign"))
			p.Pending = []PendingCheckpoint{pending}
		}},
		{"future effect step", func(p *ProcessCheckpoint) {
			pending := checkpointPending(p)
			pending.Intent.ID.Step++
			p.Pending = []PendingCheckpoint{pending}
		}},
		{"duplicate pending effect", func(p *ProcessCheckpoint) {
			pending := checkpointPending(p)
			p.Usage.PreparedEffects = 2
			p.Pending = []PendingCheckpoint{pending, pending}
		}},
		{"successful settlement pending", func(p *ProcessCheckpoint) {
			pending := checkpointPending(p)
			pending.Outcome = new(controlValue(NewSettlement(SettlementStatusSucceeded, controlValue(ParsePayload([]byte(`null`))))))
			p.Pending = []PendingCheckpoint{pending}
		}},
		{"ungranted effect capability", func(p *ProcessCheckpoint) {
			pending := checkpointPending(p)
			policy := EffectPolicy{Replay: ReplayPolicyNever, RequiredCapabilities: controlValue(NewCapabilitySet(controlValue(ParseCapability("test.external"))))}
			pending.Intent.Effect = controlValue(NewDispatcherEffect(pending.Intent.Effect.Payload(), policy))
			p.Pending = []PendingCheckpoint{pending}
		}},
		{"pending completion", func(p *ProcessCheckpoint) {
			pending := checkpointPending(p)
			p.Pending = []PendingCheckpoint{pending}
			p.Inbox = Inbox{Completion{Effect: pending.Intent.ID, Outcome: controlValue(NewSettlement(SettlementStatusSucceeded, controlValue(ParsePayload([]byte(`null`)))))}}
			p.Usage.AcceptedMessages = 1
		}},
		{"used step exceeds grant", func(p *ProcessCheckpoint) {
			p.Started.Budget.Steps = NewQuota(1)
			p.Usage.CommittedSteps = 2
		}},
		{"unlimited reaped grant below a finite parent", func(p *ProcessCheckpoint) {
			p.Started.Budget.Steps = NewQuota(5)
			p.Usage = Usage{CommittedSteps: 1, PreparedEffects: 1, AcceptedMessages: 2}
			p.ReapedChildren = []ReapedChild{{Key: controlValue(ParseChildKey("past")), SpawnLSN: 5}}
		}},
		{"inbox exceeds admission capacity", func(p *ProcessCheckpoint) {
			p.Started.Limits.MaxPendingMessages = 1
			for _, id := range []string{"first", "second"} {
				signal := Signal{ID: controlValue(ParseSignalID(id)), Payload: p.Started.Input}
				p.Receipts = append(p.Receipts, controlValue(signal.receipt()))
				p.Inbox = append(p.Inbox, signal)
			}
			p.Usage.AcceptedMessages = 2
		}},
		{"terminal wait", func(p *ProcessCheckpoint) {
			p.Terminal = &Termination{cause: TerminationCauseHostCancellation, reason: "canceled"}
			p.State, p.Waits = ExecutionState{}, []WaitCheckpoint{{Wait: kernelWait(), Pending: true}}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			log := integrityInitialLog(t)
			started := log.Entries[0].Record.(Started)
			checkpoint := Checkpoint{Processes: []ProcessCheckpoint{{Started: started, State: controlValue(NewExecutionState("fixture", started.Input))}}}
			test.change(&checkpoint.Processes[0])
			assertCheckpointRejected(t, log.Root, checkpoint)
		})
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
			Inbox: Inbox{exit}, Usage: Usage{CommittedSteps: 1, PreparedEffects: 1, AcceptedMessages: 2}},
		{Started: child, SpawnLSN: 5, Terminal: &terminal, ExitedAt: &child.At},
	}}
	cut := Log{Root: log.Root, Entries: []Entry{{LSN: 20, Epoch: 1, Record: checkpoint}}}
	if err := cut.Validate(); err != nil {
		t.Fatalf("matching retained exit rejected: %v", err)
	}
	for _, test := range []struct {
		name   string
		change func(*Checkpoint)
	}{
		{"duplicate exit", func(c *Checkpoint) {
			c.Processes[0].Inbox = append(c.Processes[0].Inbox, exit)
			c.Processes[0].Usage.AcceptedMessages++
		}},
		{"changed termination", func(c *Checkpoint) {
			c.Processes[0].Inbox = Inbox{Exit{Child: child.Process, Termination: Termination{output: controlValue(EncodePayload("changed"))}}}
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
	p.Usage.CommittedSteps, p.Usage.PreparedEffects = 1, 1
	return PendingCheckpoint{Intent: EffectIntent{
		ID:     EffectID{Process: p.Started.Process, Step: 1},
		Effect: controlValue(NewDispatcherEffect(controlValue(ParsePayload([]byte(`null`))), replayNever)),
	}}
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
			c.Processes[0].Usage = Usage{CommittedSteps: 1, PreparedEffects: 2, AcceptedMessages: 2}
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
			c.Processes[0].Usage = Usage{CommittedSteps: 1, PreparedEffects: 2, AcceptedMessages: 2}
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
			c.Processes[0].Inbox = Inbox{Exit{Child: c.Processes[1].Started.Process, Termination: Termination{output: c.Processes[1].Started.Input}}}
			c.Processes[0].Usage.AcceptedMessages = 1
		}},
		{"exited child lacks its parent message", func(c *Checkpoint) {
			child := &c.Processes[1]
			child.State, child.Terminal = ExecutionState{}, &Termination{output: child.Started.Input}
			child.ExitedAt = &child.Started.At
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			log := integrityInitialLog(t)
			parent := log.Entries[0].Record.(Started)
			key := controlValue(ParseChildKey("child"))
			child := parent
			child.Process, child.Limits = controlValue(parent.Process.Child(key)), TreeLimits{}
			checkpoint := Checkpoint{Processes: []ProcessCheckpoint{
				{Started: parent, State: controlValue(NewExecutionState("fixture", parent.Input)), Usage: Usage{CommittedSteps: 1, PreparedEffects: 1, AcceptedMessages: 1}},
				{Started: child, SpawnLSN: 5, State: controlValue(NewExecutionState("fixture", child.Input))},
			}}
			if err := (Log{Root: log.Root, Entries: []Entry{{LSN: 20, Epoch: 1, Record: checkpoint}}}).Validate(); err != nil {
				t.Fatalf("valid checkpoint baseline: %v", err)
			}
			test.change(&checkpoint)
			assertCheckpointRejected(t, log.Root, checkpoint)
		})
	}
}

func TestCheckpointUsageOwnsTheNextStepIdentity(t *testing.T) {
	log := integrityInitialLog(t)
	started := log.Entries[0].Record.(Started)
	checkpoint := Checkpoint{Processes: []ProcessCheckpoint{{
		Started: started, State: controlValue(NewExecutionState("fixture", started.Input)), Usage: Usage{CommittedSteps: 7},
	}}}
	state := controlValue(checkpoint.tree(20, 1))
	process := state.rootProcess
	step := Stepped{Process: log.Root, Step: 8, Transition: controlValue(Yield(0, nil, kernelWait())), At: recordedNow()}
	if _, err := state.apply(Entry{LSN: state.head + 1, Epoch: state.epoch, Record: step}); err != nil || process.usage.CommittedSteps != 8 {
		t.Fatalf("recovered usage did not own step admission: usage=%+v error=%v", process.usage, err)
	}
}
