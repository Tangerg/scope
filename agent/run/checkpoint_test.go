package run

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"maps"
	"math"
	"slices"
	"strings"
	"testing"
)

func TestCheckpointDescribesOneConnectedTree(t *testing.T) {
	log := integrityInitialLog(t)
	root := log.Entries[0].Record.(Started)
	top := ProcessCheckpoint{Started: root, State: must(NewExecutionState("fixture", root.Input)), Progress: ProcessProgress{CommittedSteps: 1, CompletedEffects: 1}}
	member := func(path string) ProcessCheckpoint {
		process := top
		process.Started.Process, process.Started.Limits, process.SpawnLSN = must(ParseProcessID(path)), TreeLimits{}, 5
		return process
	}
	child, grandchild := log.Root.String()+"/child", log.Root.String()+"/child/grandchild"
	exited := member(child)
	exited.State, exited.Terminal, exited.ExitedAt = ExecutionState{}, Termination{output: root.Input}, root.At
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
		{"exited child", []ProcessCheckpoint{top, exited}, true},
		{"parent exited before its child", []ProcessCheckpoint{top, exited, member(grandchild)}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			cut := Log{Root: log.Root, Entries: []Entry{{LSN: 20, Epoch: 1, Record: Checkpoint{StartedProcesses: uint64(len(test.processes)), Processes: test.processes}}}}
			if err := cut.Validate(); (err == nil) != test.admitted || err != nil && !errors.Is(err, ErrInvalidLog) {
				t.Fatalf("validation = %v", err)
			}
		})
	}
}

func TestCheckpointCountsEveryProcessItNames(t *testing.T) {
	log := integrityInitialLog(t)
	root := log.Entries[0].Record.(Started)
	reaped := func(name string, paths ...string) ReapedChild {
		child := ReapedChild{Key: must(ParseChildKey(name)), SpawnLSN: 6}
		for _, path := range paths {
			var keys []ChildKey
			for key := range strings.FieldsSeq(path) {
				keys = append(keys, must(ParseChildKey(key)))
			}
			child.Unknown = append(child.Unknown, UnknownEffects{Path: keys, Program: root.Program, Effects: []UnknownEffect{{
				Position: EffectPosition{Step: 1}, Effect: must(NewDispatcherEffect(root.Input, replayNever)), Outcome: must(NewSettlement(SettlementStatusUnknown, nullPayload)),
			}}})
		}
		return child
	}
	for _, test := range []struct {
		name             string
		ofRoot, ofMember []ReapedChild
		named            uint64
	}{
		{name: "nobody reaped", named: 2},
		{name: "a child without a trace of its own children", ofRoot: []ReapedChild{reaped("a")}, named: 3},
		{name: "an Unknown Effect of the child itself", ofRoot: []ReapedChild{reaped("a", "")}, named: 3},
		{name: "a deep descendant", ofRoot: []ReapedChild{reaped("a", "b c d")}, named: 6},
		{name: "a chain of descendants", ofRoot: []ReapedChild{reaped("a", "", "b", "b c")}, named: 5},
		{name: "a shared ancestor", ofRoot: []ReapedChild{reaped("a", "b c", "b d", "e")}, named: 7},
		{name: "equal names in two branches", ofRoot: []ReapedChild{reaped("a", "b d", "c d")}, named: 7},
		{name: "two children", ofRoot: []ReapedChild{reaped("a", "b"), reaped("b", "b")}, named: 6},
		{name: "children of a member", ofRoot: []ReapedChild{reaped("a", "b")}, ofMember: []ReapedChild{reaped("a", "b")}, named: 6},
	} {
		t.Run(test.name, func(t *testing.T) {
			process := func(started Started, spawned LSN, children int, reaped []ReapedChild) ProcessCheckpoint {
				return ProcessCheckpoint{Started: started, SpawnLSN: spawned, ReapedChildren: reaped, State: must(NewExecutionState("fixture", root.Input)),
					Progress: ProcessProgress{CommittedSteps: 1, CompletedEffects: uint64(children + len(reaped))}}
			}
			member := root
			member.Process, member.Limits = fixtureChild(log.Root, "member"), TreeLimits{}
			for started, admitted := range map[uint64]bool{test.named - 1: false, test.named: true, test.named + 1: true} {
				checkpoint := Checkpoint{StartedProcesses: started, Processes: []ProcessCheckpoint{process(root, 0, 1, test.ofRoot), process(member, 5, 0, test.ofMember)}}
				err := (Log{Root: log.Root, Entries: []Entry{{LSN: 20, Epoch: 1, Record: checkpoint}}}).Validate()
				if (err == nil) != admitted || err != nil && !errors.Is(err, ErrInvalidLog) {
					t.Errorf("%d started processes: %v", started, err)
				}
			}
		})
	}
}

func TestRecoveryRefusesACheckpointNoWriterRecords(t *testing.T) {
	fixture := newCheckpointFixture(t)
	liveKey, _ := fixture.live.Process.Key()
	fixture.admit(t, "intact", fixture.intact())
	fixture.refuse(t, "no processes", Checkpoint{})
	for name, damage := range map[string]func(root *ProcessCheckpoint){
		"waits out of order":    func(root *ProcessCheckpoint) { slices.Reverse(root.Waits) },
		"receipts out of order": func(root *ProcessCheckpoint) { slices.Reverse(root.PriorReceipts) },
		"a wait offered and withdrawn": func(root *ProcessCheckpoint) {
			root.Waits = []WaitCheckpoint{{Wait: fixture.asked, Pending: true}, {Wait: fixture.asked}}
		},
		"a wait withdrawn and offered": func(root *ProcessCheckpoint) {
			root.Waits = []WaitCheckpoint{{Wait: fixture.asked}, {Wait: fixture.asked, Pending: true}}
		},
		"a signal both queued and read": func(root *ProcessCheckpoint) {
			root.PriorReceipts = append(root.PriorReceipts, checkpointSignal("queued", "").receipt)
		},
		"two answers to one wait": func(root *ProcessCheckpoint) {
			root.Inbox = must(NewInbox(checkpointSignal("another", "answered")))
		},
		"two read answers to one wait": func(root *ProcessCheckpoint) {
			root.PriorReceipts = slices.Insert(root.PriorReceipts, 0, checkpointSignal("another", "answered").receipt)
		},
		"a child both live and reaped": func(root *ProcessCheckpoint) {
			root.ReapedChildren = []ReapedChild{{Key: liveKey, SpawnLSN: 5}}
		},
		"unknown groups out of order": func(root *ProcessCheckpoint) { slices.Reverse(root.ReapedChildren[0].Unknown) },
		"a reaped process without unknown Effects": func(root *ProcessCheckpoint) {
			root.ReapedChildren[0].Unknown[1].Effects = nil
		},
		"a definite outcome of a reaped process": func(root *ProcessCheckpoint) {
			root.ReapedChildren[0].Unknown[1].Effects[0].Outcome = fixture.completion.Outcome
		},
		"a spawned root":                  func(root *ProcessCheckpoint) { root.SpawnLSN = 5 },
		"an exit without its termination": func(root *ProcessCheckpoint) { root.ExitedAt = root.Started.At },
		"a state from before any Step":    func(root *ProcessCheckpoint) { root.Progress.CommittedSteps = 0 },
		"a state from after the end":      func(root *ProcessCheckpoint) { root.Terminal = fixture.exit.Termination },
	} {
		damaged := fixture.intact()
		damage(&damaged.Processes[0])
		fixture.refuse(t, name, damaged)
	}
}

func TestRecoveryKeepsTheBoundsOfACheckpoint(t *testing.T) {
	fixture := newCheckpointFixture(t)
	for bound, set := range map[string]func(c *Checkpoint, root *ProcessCheckpoint, beyond uint64){
		"processes named": func(c *Checkpoint, _ *ProcessCheckpoint, beyond uint64) { c.StartedProcesses = 4 - beyond },
		"processes allowed": func(c *Checkpoint, root *ProcessCheckpoint, beyond uint64) {
			c.StartedProcesses, root.Started.Limits.MaxTreeProcesses = 9+beyond, NewQuota(9)
		},
		"Effects with an outcome": func(_ *Checkpoint, root *ProcessCheckpoint, beyond uint64) {
			root.Progress.CompletedEffects = 4 - beyond
		},
		"Effects of a counter": func(_ *Checkpoint, root *ProcessCheckpoint, beyond uint64) {
			root.Progress.CompletedEffects = math.MaxUint64 - 4 + beyond
		},
		"messages of a counter": func(_ *Checkpoint, root *ProcessCheckpoint, beyond uint64) {
			root.Progress.CompletedEffects = math.MaxUint64 - 4*(1-beyond)
		},
		"Step of a pending Effect": func(_ *Checkpoint, root *ProcessCheckpoint, beyond uint64) { root.Pending[0].Position.Step += beyond },
		"Step of an outcome": func(_ *Checkpoint, root *ProcessCheckpoint, beyond uint64) {
			answered := fixture.completion
			answered.Effect.Step += beyond
			root.Inbox = must(NewInbox(answered))
		},
		"Step of a termination request": func(_ *Checkpoint, root *ProcessCheckpoint, beyond uint64) {
			root.TerminationRequest = TerminationRequest{Termination: Termination{cause: TerminationCauseHostCancellation, reason: "stop"}, Step: 1 + beyond}
		},
		"Steps of the Budget": func(c *Checkpoint, root *ProcessCheckpoint, beyond uint64) {
			root.Started.Budget.Steps, root.ReapedChildren[0].Budget.Steps, c.Processes[1].Started.Budget.Steps = NewQuota(10), NewQuota(5), NewQuota(4+beyond)
		},
		"Effects of the Budget": func(c *Checkpoint, root *ProcessCheckpoint, beyond uint64) {
			root.Started.Budget.Effects, root.ReapedChildren[0].Budget.Effects, c.Processes[1].Started.Budget.Effects = NewQuota(14), NewQuota(5), NewQuota(4+beyond)
		},
		"messages of the Budget": func(c *Checkpoint, root *ProcessCheckpoint, beyond uint64) {
			root.Started.Budget.Messages, root.ReapedChildren[0].Budget.Messages, c.Processes[1].Started.Budget.Messages = NewQuota(17), NewQuota(5), NewQuota(4+beyond)
		},
		"a grant without a bound": func(c *Checkpoint, root *ProcessCheckpoint, beyond uint64) {
			root.Started.Budget.Steps, c.Processes[1].Started.Budget.Steps = NewQuota(10), NewQuota(0)
			if beyond == 0 {
				root.ReapedChildren[0].Budget.Steps = NewQuota(0)
			}
		},
		"messages at once": func(_ *Checkpoint, root *ProcessCheckpoint, beyond uint64) {
			root.Started.Limits.MaxPendingMessages = 5 - beyond
		},
		"signals at once": func(_ *Checkpoint, root *ProcessCheckpoint, beyond uint64) {
			messages := []Message{checkpointSignal("first", ""), checkpointSignal("second", ""), checkpointSignal("third", ""), checkpointSignal("fourth", "")}
			root.Inbox, root.Started.Limits.MaxPendingMessages = must(NewInbox(messages[:3+beyond]...)), 3
		},
		"Steps of a child": func(c *Checkpoint, root *ProcessCheckpoint, beyond uint64) {
			child := &c.Processes[1]
			child.State, child.Started.Budget.Steps, child.Progress.CommittedSteps = root.State, NewQuota(3), 3+beyond
		},
	} {
		within, exceeded := fixture.intact(), fixture.intact()
		set(&within, &within.Processes[0], 0)
		set(&exceeded, &exceeded.Processes[0], 1)
		fixture.admit(t, bound+" at the bound", within)
		fixture.refuse(t, bound+" beyond the bound", exceeded)
	}
}

func TestRecoveryRefusesAnExitBeforeAnOutcome(t *testing.T) {
	fixture := newCheckpointFixture(t)
	exited := fixture.intact()
	child := &exited.Processes[1]
	child.Terminal, child.ExitedAt, child.Progress.CommittedSteps = fixture.exit.Termination, fixture.live.At, 1
	child.Pending = []EffectCheckpoint{{Position: fixture.unknown.Position, Effect: fixture.unknown.Effect}}
	fixture.refuse(t, "an exit before an outcome", exited)

	child.Pending[0] = fixture.unknown
	cut := Log{Root: fixture.root.Process, Entries: []Entry{{LSN: 20, Epoch: 1, Record: exited}}}
	if err := cut.Validate(); err != nil {
		t.Errorf("an exit with an Unknown Effect was refused: %v", err)
	}
}

func TestRecoveryRefusesARepeatedMember(t *testing.T) {
	fixture := newCheckpointFixture(t)
	wire := fixture.wire(t)
	lists := make(map[string]bool)
	repeatEachMember(wire, func(list string) {
		if list != "path" {
			lists[list] = true
			fixture.refuse(t, "a repeated member of "+list, wire)
		}
	})
	if got, want := slices.Sorted(maps.Keys(lists)), []string{"effects", "inbox", "pending", "prior_receipts", "processes", "reaped_children", "unknown", "waits"}; !slices.Equal(got, want) {
		t.Fatalf("repeated the members of %v, want %v", got, want)
	}
	fixture.admit(t, "without a repeated member", wire)
}

func TestRecoveryRefusesAMissingMember(t *testing.T) {
	fixture := newCheckpointFixture(t)
	wire := fixture.wire(t)
	optional := []string{
		"checkpoint.processes.inbox.signal.wait", "checkpoint.processes.pending.outcome", "checkpoint.processes.prior_receipts.wait",
		"checkpoint.processes.waits.wait.max_answer_bytes", "checkpoint.processes.waits.wait.question",
	}
	omitEachMember(wire, "checkpoint", func(member string) {
		if !slices.Contains(optional, member) {
			fixture.refuse(t, "without "+member, wire)
		} else if _, err := DecodeRecord(RecordKindCheckpoint, wireOf(t, wire)); err != nil {
			t.Errorf("%s is not optional: %v", member, err)
		}
	})
	fixture.admit(t, "without a missing member", wire)
}

// checkpointFixture recovers one tree from the checkpoints that a test damages.
type checkpointFixture struct {
	runtime *Runtime
	program Program[string, string]
	store   *integrityStore

	root       Started
	live       Started
	unknown    EffectCheckpoint
	completion Completion
	exit       Exit
	asked      Wait
}

func newCheckpointFixture(t *testing.T) *checkpointFixture {
	t.Helper()
	store := new(integrityStore)
	runtime, program := integrityRuntime(t, store)
	root := integrityInitialLog(t).Entries[0].Record.(Started)
	live := root
	live.Process, live.Limits = fixtureChild(root.Process, "live"), TreeLimits{}
	return &checkpointFixture{
		runtime: runtime,
		program: program,
		store:   store,
		root:    root,
		live:    live,
		unknown: EffectCheckpoint{
			Position: EffectPosition{Step: 1},
			Effect:   must(NewDispatcherEffect(root.Input, replayNever)),
			Outcome:  must(NewSettlement(SettlementStatusUnknown, nullPayload)),
		},
		completion: Completion{
			Effect:  EffectPosition{Step: 1, Index: 1}.ID(root.Process),
			Outcome: must(NewSettlement(SettlementStatusSucceeded, nullPayload)),
		},
		exit:  Exit{Child: live.Process, Termination: Termination{output: root.Input}},
		asked: Wait{Key: must(ParseWaitKey("asked")), Question: must(EncodePayload("Continue?")), MaxAnswerBytes: 128},
	}
}

// intact returns a checkpoint that has every member that a record can have.
func (c *checkpointFixture) intact() Checkpoint {
	later := c.asked
	later.Key = must(ParseWaitKey("later"))
	rejection := StartRejection{
		Child:   fixtureChild(c.root.Process, "rejected"),
		Failure: NewFailureClassification(FailureKindContract, "test.child.rejected").Failure("refused"),
	}
	return Checkpoint{StartedProcesses: 4, Processes: []ProcessCheckpoint{
		{
			Started:       c.root,
			State:         must(NewExecutionState("fixture", c.root.Input)),
			Inbox:         must(NewInbox(c.completion, c.exit, rejection, checkpointSignal("queued", ""))),
			Progress:      ProcessProgress{CommittedSteps: 1, CompletedEffects: 4},
			PriorReceipts: []SignalReceipt{checkpointSignal("answer", "answered").receipt, checkpointSignal("consumed", "").receipt},
			ReapedChildren: []ReapedChild{{Key: must(ParseChildKey("reaped")), SpawnLSN: 5, Unknown: []UnknownEffects{
				{Program: c.root.Program, Effects: []UnknownEffect{UnknownEffect(c.unknown)}},
				{Path: []ChildKey{must(ParseChildKey("leaf"))}, Program: c.root.Program, Effects: []UnknownEffect{UnknownEffect(c.unknown)}},
			}}},
			Waits:   []WaitCheckpoint{{Wait: c.asked, Pending: true}, {Wait: later}},
			Pending: []EffectCheckpoint{c.unknown},
		},
		{Started: c.live, SpawnLSN: 6},
	}}
}

// wire returns the members of the intact checkpoint, which a test can change
// in ways that a [Checkpoint] cannot express.
func (c *checkpointFixture) wire(t *testing.T) any {
	t.Helper()
	var wire any
	if err := jsonv2.Unmarshal(wireOf(t, c.intact()), &wire); err != nil {
		t.Fatal(err)
	}
	return wire
}

func (c *checkpointFixture) recoverFrom(t *testing.T, checkpoint any) error {
	t.Helper()
	c.store.appends = 0
	record, err := DecodeRecord(RecordKindCheckpoint, wireOf(t, checkpoint))
	if err != nil {
		return err
	}
	c.store.log = Log{Root: c.root.Process, Entries: []Entry{{LSN: 20, Epoch: 1, Record: record}}}
	_, err = c.runtime.Recover(t.Context(), c.program, c.root.Process)
	return err
}

func (c *checkpointFixture) refuse(t *testing.T, name string, checkpoint any) {
	t.Helper()
	if err := c.recoverFrom(t, checkpoint); !errors.Is(err, ErrInvalidLog) || c.store.appends != 0 {
		t.Errorf("%s: recovery = %v after %d appends, want %v before the first", name, err, c.store.appends, ErrInvalidLog)
	}
}

// admit requires the recovery to reach the append that activates its writer.
// The store fails that append.
func (c *checkpointFixture) admit(t *testing.T, name string, checkpoint any) {
	t.Helper()
	if err := c.recoverFrom(t, checkpoint); errors.Is(err, ErrInvalidLog) || c.store.appends != 1 {
		t.Errorf("%s: recovery = %v after %d appends, want one append", name, err, c.store.appends)
	}
}

// checkpointSignal returns a signal that answers wait, unless wait is empty.
func checkpointSignal(id, wait string) Signal {
	config := SignalConfig{ID: must(ParseSignalID(id)), Payload: must(EncodePayload(42))}
	if wait != "" {
		config.Wait = must(ParseWaitKey(wait))
	}
	return must(NewSignal(config))
}

func repeatEachMember(node any, repeated func(list string)) {
	switch node := node.(type) {
	case []any:
		for _, member := range node {
			repeatEachMember(member, repeated)
		}
	case map[string]any:
		for name, value := range node {
			if list, ok := value.([]any); ok {
				for index, member := range list {
					node[name] = slices.Insert(slices.Clone(list), index, member)
					repeated(name)
				}
				node[name] = list
			}
			repeatEachMember(value, repeated)
		}
	}
}

func omitEachMember(node any, path string, omitted func(member string)) {
	switch node := node.(type) {
	case []any:
		for _, member := range node {
			omitEachMember(member, path, omitted)
		}
	case map[string]any:
		for name, value := range maps.Clone(node) {
			delete(node, name)
			omitted(path + "." + name)
			node[name] = value
			omitEachMember(value, path+"."+name, omitted)
		}
	}
}

func TestAnExhaustedProcessCounterAdmitsNoStart(t *testing.T) {
	root := integrityInitialLog(t).Entries[0].Record.(Started)
	root.Limits.MaxTreeProcesses = Quota{}
	key := must(ParseChildKey("worker"))
	start := must(NewChildStartEffect(ChildSpec{Key: key, Program: root.Program, Input: root.Input}))
	spawned := Spawned{Process: must(root.Process.Child(key)), Program: root.Program, Position: EffectPosition{Step: 1}, At: root.At}
	for started, want := range map[uint64]error{math.MaxUint64 - 1: nil, math.MaxUint64: ErrCounterExhausted} {
		state := must(Checkpoint{StartedProcesses: started, Processes: []ProcessCheckpoint{{
			Started: root, State: must(NewExecutionState("fixture", root.Input)), Progress: ProcessProgress{CommittedSteps: 1},
			Pending: []EffectCheckpoint{{Position: spawned.Position, Effect: start}},
		}}}.tree(20, 1))
		if _, err := state.fold(Entry{LSN: 21, Epoch: 1, Record: spawned}); !errors.Is(err, want) {
			t.Errorf("a start after %d processes: %v, want %v", started, err, want)
		}
	}
}

func TestCheckpointProgressOwnsTheNextStepIdentity(t *testing.T) {
	log := integrityInitialLog(t)
	started := log.Entries[0].Record.(Started)
	checkpoint := Checkpoint{StartedProcesses: 1, Processes: []ProcessCheckpoint{{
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
	damaged := Checkpoint{StartedProcesses: 1, Processes: []ProcessCheckpoint{{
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
