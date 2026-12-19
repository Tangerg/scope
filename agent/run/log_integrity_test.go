package run

import (
	"bytes"
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"iter"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSignalReceiptRequiresTheCompleteWireValue(t *testing.T) {
	// The payload fits JSON's nesting limit in isolation, but not inside a Signal.
	const depth = 10_000
	payload := controlValue(ParsePayload([]byte(strings.Repeat("[", depth) + "0" + strings.Repeat("]", depth))))
	signal := Signal{ID: controlValue(ParseSignalID("deep")), Payload: payload}
	if _, err := jsonv2.Marshal(signal); err == nil {
		t.Fatal("test requires an unencodable envelope")
	}
	log := integrityInitialLog(t)
	log = integrityAppend(log, SignalAdmitted{Process: log.Root, Signal: signal, At: log.Entries[0].Record.(Started).At})
	if err := log.Validate(); !errors.Is(err, ErrInvalidLog) || !errors.Is(err, ErrInvalidMessage) {
		t.Errorf("admission of incomplete signal: %v", err)
	}
	runtime, _ := integrityRuntime(t, &integrityStore{log: log})
	if history, err := runtime.History(t.Context(), log.Root); !errors.Is(err, ErrInvalidLog) || len(history.Entries) != 0 {
		t.Errorf("history returned %d entries, error %v", len(history.Entries), err)
	}
	if _, _, err := runtime.reapedReceipts(t.Context(), log.Root, log.Root, 1); !errors.Is(err, ErrInvalidLog) || !errors.Is(err, ErrInvalidMessage) {
		t.Errorf("receipt reconstruction from incomplete signal: %v", err)
	}
}

func TestSignalReceiptUsesTheSignalWireEncoding(t *testing.T) {
	id := controlValue(ParseSignalID("wire"))
	for _, signal := range []Signal{
		{ID: id, Payload: nullPayload},
		{ID: id, Wait: kernelWait().Key, Payload: controlValue(ParsePayload([]byte(`{"b":["<>&\u2028",true],"a":1.00}`)))},
	} {
		want := SignalReceipt{ID: signal.ID, Wait: signal.Wait, Digest: ComputeDigest(controlValue(jsonv2.Marshal(signal)))}
		if got := controlValue(signal.receipt()); got != want {
			t.Fatalf("receipt %v, want %v", got, want)
		}
	}
}

func TestCheckpointRejectsAnInconsistentMaterialization(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*Checkpoint)
	}{
		{"empty process tree", func(c *Checkpoint) { c.Processes = nil }},
		{"duplicate process", func(c *Checkpoint) { c.Processes = append(c.Processes, c.Processes[0]) }},
		{"foreign process", func(c *Checkpoint) { c.Processes[0].Started.Process = controlValue(ParseProcessID("another-root")) }},
		{"live process without state", func(c *Checkpoint) { c.Processes[0].State = ExecutionState{} }},
		{"terminal process with state", func(c *Checkpoint) {
			c.Processes[0].Terminal = &Termination{output: controlValue(EncodePayload("done"))}
		}},
		{"exit of a live process", func(c *Checkpoint) { c.Processes[0].ExitedAt = &c.Processes[0].Started.At }},
		{"child the parent never adopted", func(c *Checkpoint) {
			child := c.Processes[0]
			child.Started.Process = controlValue(c.Processes[0].Started.Process.Child(controlValue(ParseChildKey("orphan"))))
			child.Started.Limits = TreeLimits{}
			c.Processes = append(c.Processes, child)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			log := integrityInitialLog(t)
			started := log.Entries[0].Record.(Started)
			checkpoint := Checkpoint{Processes: []ProcessCheckpoint{{Started: started, State: controlValue(NewExecutionState("fixture", started.Input))}}}
			cut := Log{Root: log.Root, Entries: []Entry{{LSN: log.Head() + 1, Epoch: log.Epoch(), Record: checkpoint}}}
			if err := cut.Validate(); err != nil {
				t.Fatalf("valid recovery baseline: %v", err)
			}
			test.change(&checkpoint)
			cut.Entries[0].Record = checkpoint
			if err := cut.Validate(); !errors.Is(err, ErrInvalidLog) {
				t.Fatalf("inconsistent checkpoint accepted: %v", err)
			}
			store := &integrityStore{log: cut}
			runtime, program := integrityRuntime(t, store)
			if _, err := runtime.Recover(t.Context(), program, log.Root); !errors.Is(err, ErrInvalidLog) {
				t.Fatalf("recovered an inconsistent checkpoint: %v", err)
			}
			if store.appends != 0 {
				t.Fatal("invalid checkpoint advanced the writer epoch")
			}
		})
	}
}

// recoveryCutStore serves Load but refuses history, proving that recovery is
// bounded by the newest checkpoint rather than by the age of the tree.
type recoveryCutStore struct{ *MemoryStore }

func (recoveryCutStore) Read(context.Context, ProcessID, LSN) iter.Seq2[Entry, error] {
	return func(yield func(Entry, error) bool) {
		yield(Entry{}, errors.New("recovery read history before its checkpoint"))
	}
}

func TestRecoveryResumesFromTheNewestCheckpointWithoutHistory(t *testing.T) {
	store := NewMemoryStore()
	original := kernelRuntime(t, Config{Store: store, CheckpointInterval: 1})
	program := lifecycleEchoProgram(t, original, "test.checkpoint_cut")
	handle := controlValue(original.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	for entry, err := range handle.Observe(ctx, 0) {
		if err != nil {
			t.Fatal(err)
		}
		if _, checkpoint := entry.Record.(Checkpoint); checkpoint {
			break
		}
	}
	if err := original.Close(ctx); err != nil {
		t.Fatal(err)
	}
	cut, _, err := store.Load(ctx, handle.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, checkpoint := cut.Entries[0].Record.(Checkpoint); !checkpoint || cut.Entries[0].LSN == 1 {
		t.Fatalf("Load returned history instead of the recovery cut: first LSN %d", cut.Entries[0].LSN)
	}
	replacement := kernelRuntime(t, Config{Store: recoveryCutStore{store}})
	recovered := controlValue(replacement.Recover(ctx, lifecycleEchoProgram(t, replacement, "test.checkpoint_cut"), handle.ID()))
	if err := recovered.Answer(ctx, kernelWait().Key, 42); err != nil {
		t.Fatal(err)
	}
	if result := controlValue(recovered.Await(ctx)); controlValue(result.Output()) != 42 {
		t.Fatal("recovery from the checkpoint changed the outcome")
	}
}

func TestFoldRequiresTheActualOverlapEntry(t *testing.T) {
	log := integrityAppend(integrityInitialLog(t), Activated{})
	misplaced := log.Entries[2]
	misplaced.LSN++
	for _, test := range []struct {
		name    string
		entries []Entry
	}{
		{"wrong position in the same epoch", []Entry{log.Entries[0], log.Entries[1], misplaced}},
		{"missing activation", []Entry{log.Entries[0], log.Entries[2]}},
		{"no start or checkpoint", log.Entries[1:]},
	} {
		t.Run(test.name, func(t *testing.T) {
			var fold Fold
			if err := fold.Advance(log, nil); err != nil {
				t.Fatal(err)
			}
			err := fold.Advance(Log{Root: log.Root, Entries: test.entries}, nil)
			if !errors.Is(err, ErrInvalidLog) || fold.Head() != 0 {
				t.Fatalf("invalid overlap returned %v at position %d", err, fold.Head())
			}
		})
	}
}

func TestExitedMustRepeatTheCommittedTerminalIntent(t *testing.T) {
	log := integrityInitialLog(t)
	started := log.Entries[0].Record.(Started)
	accepted := controlValue(EncodePayload("accepted"))
	committed := integrityAppend(log, Stepped{Process: log.Root, Step: 1, Transition: controlValue(Complete(0, accepted)), At: recordedNow()})
	exit := Exited{Process: log.Root, Termination: Termination{output: accepted}, At: started.At}
	if err := integrityAppend(committed, exit).Validate(); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		log  Log
	}{
		{"without terminal intent", integrityAppend(log, exit)},
		{"different output", integrityAppend(committed, Exited{Process: log.Root, Termination: Termination{output: controlValue(EncodePayload("forged"))}, At: started.At})},
		{"different cause", integrityAppend(committed, Exited{Process: log.Root, Termination: Termination{cause: TerminationCauseHostCancellation, reason: "forged cancellation"}, At: started.At})},
		{"duplicate exit", integrityAppend(committed, exit, exit)},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := test.log.Validate(); !errors.Is(err, ErrInvalidLog) {
				t.Fatalf("accepted a contradictory terminal record: %v", err)
			}
		})
	}
}

func TestChildStartedRequiresItsExactCommittedChildStart(t *testing.T) {
	log := integrityInitialLog(t)
	parent := log.Entries[0].Record.(Started)
	key := controlValue(ParseChildKey("child"))
	child := Started{Process: controlValue(log.Root.Child(key)), Program: parent.Program, Input: parent.Input, At: parent.At}
	if err := integrityAppend(log, child).Validate(); !errors.Is(err, ErrInvalidChildStart) {
		t.Fatalf("child started without a child-start intent: %v", err)
	}
	childStart := controlValue(NewChildStartEffect(ChildSpec{Key: key, ProgramRef: child.Program, Input: child.Input}))
	prepared := integrityAppend(log, Stepped{Process: log.Root, Step: 1, Transition: controlValue(Yield(0, []Effect{childStart})), At: parent.At})
	settled := EffectSettled{ID: EffectID{Process: log.Root, Step: 1}, Outcome: controlValue(NewSettlement(SettlementStatusSucceeded, controlValue(EncodePayload(child.Process)))), At: parent.At}
	if err := integrityAppend(prepared, child).Validate(); !errors.Is(err, ErrInvalidLog) {
		t.Fatalf("child Started became visible without its child-start receipt: %v", err)
	}
	if err := integrityAppend(prepared, child, settled).Validate(); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		change func(*Started)
	}{
		{"input", func(s *Started) { s.Input = controlValue(EncodePayload("another input")) }},
		{"key", func(s *Started) {
			s.Process = controlValue(log.Root.Child(controlValue(ParseChildKey("another-child"))))
		}},
		{"root policy duplicated", func(s *Started) { s.Limits = parent.Limits }},
	} {
		t.Run(test.name, func(t *testing.T) {
			changed := child
			test.change(&changed)
			if err := integrityAppend(prepared, changed, settled).Validate(); !errors.Is(err, ErrInvalidLog) {
				t.Fatalf("child Started disagreed with its child start: %v", err)
			}
		})
	}
	for _, test := range []struct {
		name   string
		change func(*EffectSettled)
	}{
		{"different effect", func(s *EffectSettled) { s.ID.Index++ }},
		{"different process", func(s *EffectSettled) {
			s.Outcome = controlValue(NewSettlement(SettlementStatusSucceeded, controlValue(EncodePayload(log.Root))))
		}},
		{"failed admission", func(s *EffectSettled) {
			s.Outcome = controlValue(NewFailedSettlement(controlValue(NewFailure(FailureKindContract, "test.child.rejected", "rejected")), Payload{}))
		}},
		{"unknown admission", func(s *EffectSettled) {
			s.Outcome = controlValue(NewSettlement(SettlementStatusUnknown, controlValue(ParsePayload([]byte(`"uncertain"`)))))
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			changed := settled
			test.change(&changed)
			if err := integrityAppend(prepared, child, changed).Validate(); !errors.Is(err, ErrInvalidLog) {
				t.Fatalf("child Started disagreed with its committed admission receipt: %v", err)
			}
		})
	}
	if err := integrityAppend(prepared, child, Activated{}, settled).Validate(); !errors.Is(err, ErrInvalidLog) {
		t.Fatalf("activation split child Started from its child-start receipt: %v", err)
	}
}

func TestFrameworkAcknowledgmentRequiresTheCommittedRecipientChange(t *testing.T) {
	log := integrityInitialLog(t)
	parent := log.Entries[0].Record.(Started)
	key := controlValue(ParseChildKey("child"))
	child := Started{Process: controlValue(log.Root.Child(key)), Program: parent.Program, Input: parent.Input, At: parent.At}
	childStart := controlValue(NewChildStartEffect(ChildSpec{Key: key, ProgramRef: child.Program, Input: child.Input}))
	childStarted := integrityAppend(log,
		Stepped{Process: log.Root, Step: 1, Transition: controlValue(Yield(0, []Effect{childStart})), At: parent.At},
		child, EffectSettled{ID: EffectID{Process: log.Root, Step: 1}, Outcome: controlValue(NewSettlement(SettlementStatusSucceeded, controlValue(EncodePayload(child.Process)))), At: parent.At})
	signal := Signal{ID: controlValue(ParseSignalID("message")), Payload: controlValue(EncodePayload("delivered"))}
	for _, test := range []struct {
		name   string
		effect func(ProcessID) Effect
		change func(ProcessID) Record
	}{
		{"send", func(process ProcessID) Effect { return controlValue(NewChildSignalEffect(process, signal)) }, func(process ProcessID) Record {
			return SignalAdmitted{Process: process, Signal: signal, At: parent.At}
		}},
		{"cancel", func(process ProcessID) Effect { return controlValue(NewChildCancelEffect(process, "stop child")) }, func(process ProcessID) Record {
			return ControlRequested{Origin: ControlOriginParent, Process: process, Kind: ControlCancel, Reason: "stop child", At: parent.At}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			effect := test.effect(child.Process)
			prepared := integrityAppend(childStarted, Stepped{Process: log.Root, Step: 2, Delivered: 1, Transition: controlValue(Yield(1, []Effect{effect})), At: parent.At})
			receipt := EffectSettled{ID: EffectID{Process: log.Root, Step: 2}, Outcome: controlValue(NewSettlement(SettlementStatusSucceeded, controlValue(ParsePayload([]byte(`{}`))))), At: parent.At}
			if err := integrityAppend(prepared, test.change(child.Process), receipt).Validate(); err != nil {
				t.Fatalf("valid framework operation rejected: %v", err)
			}
			if err := integrityAppend(prepared, receipt).Validate(); !errors.Is(err, ErrInvalidLog) {
				t.Fatalf("framework acknowledgment invented an uncommitted recipient change: %v", err)
			}
			if changed, isSignal := test.change(child.Process).(SignalAdmitted); isSignal {
				changed.Signal.Payload = controlValue(EncodePayload("another value"))
				if err := integrityAppend(prepared, changed, receipt).Validate(); !errors.Is(err, ErrInvalidLog) {
					t.Fatalf("framework acknowledgment accepted a different signal payload: %v", err)
				}
			}
			unauthorized := test.effect(log.Root)
			wrongParent := integrityAppend(childStarted, Stepped{Process: log.Root, Step: 2, Delivered: 1, Transition: controlValue(Yield(1, []Effect{unauthorized})), At: parent.At}, test.change(log.Root), receipt)
			if err := wrongParent.Validate(); !errors.Is(err, ErrInvalidLog) {
				t.Fatalf("framework acknowledgment invented direct-child authority: %v", err)
			}
		})
	}
}

func TestEffectPolicyIsCommittedWithTheStep(t *testing.T) {
	log := integrityInitialLog(t)
	started := log.Entries[0].Record.(Started)
	capabilities := controlValue(NewCapabilitySet(controlValue(ParseCapability("test.external"))))
	key := controlValue(ParseChildKey("child"))
	child := controlValue(log.Root.Child(key))
	for _, framework := range []Effect{
		controlValue(NewChildStartEffect(ChildSpec{Key: key, ProgramRef: started.Program, Input: started.Input})),
		controlValue(NewChildSignalEffect(child, Signal{ID: controlValue(ParseSignalID("answer")), Payload: started.Input})),
		controlValue(NewChildCancelEffect(child, "stop")),
	} {
		if policy := framework.Policy(); !policy.Equal(replaySameIdentity) {
			t.Errorf("framework Effect policy = %+v, want the kernel's own", policy)
		}
	}
	policy := EffectPolicy{Replay: ReplayPolicySameIdentity, RequiredCapabilities: capabilities}
	call := controlValue(NewDispatcherEffect(started.Input, policy))
	step := Stepped{Process: log.Root, Step: 1, Transition: controlValue(Yield(0, []Effect{call})), At: started.At}
	kind, encoded, err := EncodeRecord(step)
	if err != nil {
		t.Fatal(err)
	}
	decoded := controlValue(DecodeRecord(kind, encoded)).(Stepped)
	if intents := slices.Collect(decoded.Intents()); len(intents) != 1 || !intents[0].Effect.Policy().Equal(policy) || intents[0].ID != (EffectID{Process: log.Root, Step: 1}) {
		t.Fatalf("committed intents = %+v", intents)
	}
	if err := integrityAppend(log, step).Validate(); !errors.Is(err, ErrInvalidCapability) {
		t.Fatalf("an ungranted capability was committed: %v", err)
	}
	started.Capabilities = capabilities
	log.Entries[0].Record = started
	if err := integrityAppend(log, step).Validate(); err != nil {
		t.Fatalf("a granted capability was rejected: %v", err)
	}
}

func TestTerminalCheckpointHasNoOpaqueExecutionState(t *testing.T) {
	for _, exited := range []bool{false, true} {
		name := "terminal intent"
		if exited {
			name = "exited"
		}
		t.Run(name, func(t *testing.T) {
			log := integrityInitialLog(t)
			started := log.Entries[0].Record.(Started)
			terminal := Termination{output: started.Input}
			log = integrityAppend(log, Stepped{Process: log.Root, Step: 1, Transition: controlValue(Complete(0, started.Input)), At: recordedNow()})
			process := ProcessCheckpoint{Started: started, Usage: Usage{CommittedSteps: 1}, Terminal: &terminal}
			if exited {
				exit := Exited{Process: log.Root, Termination: terminal, At: started.At}
				log = integrityAppend(log, exit)
				process.ExitedAt = &exit.At
			}
			checkpoint := Checkpoint{Processes: []ProcessCheckpoint{process}}
			if err := integrityAppend(log, checkpoint).Validate(); err != nil {
				t.Fatal(err)
			}
			checkpoint.Processes[0].State = controlValue(NewExecutionState("fixture", started.Input))
			if err := integrityAppend(log, checkpoint).Validate(); !errors.Is(err, ErrInvalidLog) {
				t.Fatalf("terminal checkpoint retained mutable execution state: %v", err)
			}
		})
	}
}

func TestRecordBoundaryRejectsPointersAndForeignVariants(t *testing.T) {
	started := integrityInitialLog(t).Entries[0].Record.(Started)
	for _, record := range []Record{nil, (*Started)(nil), &started, (*Activated)(nil), &Activated{}, foreignIntegrityRecord{}} {
		if _, _, err := EncodeRecord(record); !errors.Is(err, ErrInvalidLog) {
			t.Fatalf("record %T accepted: %v", record, err)
		}
	}
}

func TestLogWireRejectsInvalidCoordinatesAndVariants(t *testing.T) {
	for _, wire := range []struct {
		kind RecordKind
		body string
	}{
		{"unknown", `{}`},
		{RecordKindActivated, `null`},
		{RecordKindActivated, `{"epoch":1}`},
		{RecordKindActivated, `{"epoch":0}`},
		{RecordKindActivated, `{"epoch":1,"epoch":2}`},
		{RecordKindActivated, `{"epoch":1,"other":true}`},
		{RecordKindSignalAdmitted, `null`},
	} {
		if _, err := DecodeRecord(wire.kind, []byte(wire.body)); !errors.Is(err, ErrInvalidLog) {
			t.Fatalf("decoded invalid %s %s: %v", wire.kind, wire.body, err)
		}
	}
	log := integrityInitialLog(t)
	batch := controlValue(NewBatch(log.Root, 0, 0, log.Entries[0].Record, log.Entries[1].Record))
	canonical := controlValue(jsonv2.Marshal(batch))
	for _, change := range []func(*batchWire){
		func(w *batchWire) { w.Epoch++ },
		func(w *batchWire) { w.Records[1].Body = []byte(`{"epoch":2}`) },
		func(w *batchWire) { w.After++ },
		func(w *batchWire) { w.Records = nil },
	} {
		var wire batchWire
		if err := jsonv2.Unmarshal(canonical, &wire); err != nil {
			t.Fatal(err)
		}
		change(&wire)
		data := controlValue(jsonv2.Marshal(wire))
		decoded := batch
		if err := jsonv2.Unmarshal(data, &decoded); err == nil || !bytes.Equal(canonical, controlValue(jsonv2.Marshal(decoded))) {
			t.Fatalf("invalid wire replaced the admitted batch: %s", data)
		}
	}
	for _, change := range []struct{ from, to string }{
		{`"epoch":0,`, ``},
		{`"after":0,`, ``},
		{`"epoch":0`, `"epoch":null`},
		{`"after":0`, `"after":null`},
		{`"records":`, `"entries":`},
		{`"records":[{`, `"records":[{"lsn":1,`},
	} {
		data := bytes.Replace(canonical, []byte(change.from), []byte(change.to), 1)
		decoded := batch
		if err := jsonv2.Unmarshal(data, &decoded); err == nil || !bytes.Equal(canonical, controlValue(jsonv2.Marshal(decoded))) {
			t.Fatalf("missing or repeated coordinates replaced a batch: %s", data)
		}
	}
	entry := log.Entries[0]
	wire := controlValue(jsonv2.Marshal(entry))
	for _, invalid := range [][]byte{
		bytes.Replace(wire, []byte(`"epoch":0,`), nil, 1),
		bytes.Replace(wire, []byte(`"lsn":1`), []byte(`"lsn":0`), 1),
	} {
		if err := jsonv2.Unmarshal(invalid, &entry); err == nil || !bytes.Equal(wire, controlValue(jsonv2.Marshal(entry))) {
			t.Fatalf("invalid coordinates replaced an entry: %s", invalid)
		}
	}
	entry.LSN = 0
	if _, err := jsonv2.Marshal(entry); !errors.Is(err, ErrInvalidLog) {
		t.Fatalf("zero LSN was encodable: %v", err)
	}
}

type foreignIntegrityRecord struct{}

func (foreignIntegrityRecord) recordKind() RecordKind { return RecordKindStarted }
func (foreignIntegrityRecord) valid() bool            { return true }

type integrityStore struct {
	log     Log
	appends int
}

func (i *integrityStore) Load(context.Context, ProcessID) (Log, bool, error) {
	return Log{Root: i.log.Root, Entries: cloneEntries(i.log.Entries)}, true, nil
}

func (i *integrityStore) Read(_ context.Context, _ ProcessID, after LSN) iter.Seq2[Entry, error] {
	return func(yield func(Entry, error) bool) {
		for _, entry := range i.log.Entries {
			if entry.LSN > after && !yield(entry, nil) {
				return
			}
		}
	}
}

func (i *integrityStore) Append(context.Context, Batch) error {
	i.appends++
	return errors.New("unexpected append while validating a corrupt log")
}

func integrityRuntime(t *testing.T, store Store) (*Runtime, Program[string, string]) {
	t.Helper()
	runtime := controlValue(New(t.Context(), Config{Store: store, Build: "run.log-integrity"}))
	t.Cleanup(func() {
		if err := runtime.Close(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	program := controlValue(Bind[string, string](runtime.Compiler(), BindingConfig{Definition: newTypedFixtureDefinition[string](t, "test.log-integrity"), Revision: "one"}))
	return runtime, program
}

func integrityInitialLog(t *testing.T) Log {
	t.Helper()
	_, program := integrityRuntime(t, NewMemoryStore())
	root := controlValue(ParseProcessID("log-integrity"))
	started := Started{Process: root, Program: program.ProgramRef(), Input: controlValue(EncodePayload("input")), Limits: DefaultTreeLimits(), At: time.Unix(1, 0).UTC()}
	batch := controlValue(NewBatch(root, 0, 0, started, Activated{}))
	return Log{Root: root, Entries: batch.Entries()}
}

func integrityAppend(log Log, records ...Record) Log {
	// Recovery fixtures deliberately include records no live batch could admit.
	previous := Entry{Epoch: log.Epoch(), LSN: log.Head()}
	entries := slices.Clone(log.Entries)
	for _, record := range records {
		previous = previous.next(record)
		entries = append(entries, previous)
	}
	return Log{Root: log.Root, Entries: entries}
}

func TestSteppedIntentsRetainTheIdentitiesDeclaredByTheTurn(t *testing.T) {
	turn := Turn{Process: controlValue(ParseProcessID("ordering")), Step: 7}
	var effects []Effect
	var declared []EffectIntent
	for _, value := range []int{42, 5, 18} {
		effect := controlValue(NewDispatcherEffect(controlValue(EncodePayload(value)), replayNever))
		declared = append(declared, EffectIntent{ID: turn.NextEffectID(effects), Effect: effect})
		effects = append(effects, effect)
	}
	step := Stepped{Process: turn.Process, Step: turn.Step, Transition: controlValue(Yield(0, effects))}
	intents := step.Intents()
	clear(effects)
	clear(step.Transition.Effects())
	var visited int
	intents(func(EffectIntent) bool {
		visited++
		return false
	})
	if visited != 1 {
		t.Fatalf("visited %d intents after stopping at the first", visited)
	}
	got := slices.Collect(intents)
	if len(got) != len(declared) || step.Transition.EffectCount() != len(declared) {
		t.Fatal("committed effect count changed")
	}
	for i, want := range declared {
		if got[i].ID != want.ID || !got[i].Effect.Equal(want.Effect) {
			t.Fatalf("committed intent %d differs from its declaration", i)
		}
	}
}

func TestPendingEffectsFollowDeclarationOrder(t *testing.T) {
	root := controlValue(ParseProcessID("ordering"))
	process := newProcessState(Started{Process: root})
	for _, step := range []uint64{10, 9, 2} {
		id := EffectID{Process: root, Step: step}
		process.pending[id] = effectState{}
	}
	var steps []uint64
	for _, pending := range process.orderedPending() {
		steps = append(steps, pending.Intent.ID.Step)
	}
	if !slices.Equal(steps, []uint64{2, 9, 10}) {
		t.Fatalf("pending order %v is not declaration order", steps)
	}
}

func TestRepeatedUnknownRequiresAReplayableEffect(t *testing.T) {
	for _, policy := range []EffectPolicy{replayNever, replaySameIdentity} {
		t.Run(policy.Replay.String(), func(t *testing.T) {
			log := integrityInitialLog(t)
			started := log.Entries[0].Record.(Started)
			effect := controlValue(NewDispatcherEffect(started.Input, policy))
			id := EffectID{Process: log.Root, Step: 1}
			unknown := controlValue(NewSettlement(SettlementStatusUnknown, started.Input))
			log = integrityAppend(log,
				Stepped{Process: log.Root, Step: 1, Transition: controlValue(Yield(0, []Effect{effect})), At: started.At},
				EffectSettled{ID: id, Outcome: unknown, At: started.At})
			if err := log.Validate(); err != nil {
				t.Fatal(err)
			}
			repeated := integrityAppend(log, EffectSettled{ID: id, Outcome: controlValue(NewSettlement(SettlementStatusUnknown, nullPayload)), At: started.At})
			err := repeated.Validate()
			if policy.Replay == ReplayPolicyNever {
				if !errors.Is(err, ErrInvalidLog) || !errors.Is(err, ErrEffectReplayForbidden) {
					t.Fatalf("unrepeatable evidence replaced: %v", err)
				}
			} else if err != nil {
				t.Fatalf("valid replay rejected: %v", err)
			}
		})
	}
}
