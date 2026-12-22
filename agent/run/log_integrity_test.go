package run

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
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
	config := SignalConfig{ID: controlValue(ParseSignalID("deep")), Payload: payload}
	if _, err := jsonv2.Marshal(config); err == nil {
		t.Fatal("test requires an unencodable envelope")
	}
	signal, err := NewSignal(config)
	if !errors.Is(err, ErrInvalidMessage) || signal.Valid() {
		t.Fatalf("constructed unencodable Signal: %v", err)
	}
	if _, err := NewInbox(signal); !errors.Is(err, ErrInvalidMessage) {
		t.Fatal(err)
	}
	log := integrityInitialLog(t)
	root := log.Entries[0].Record.(Started)
	admitted := SignalAdmitted{Process: log.Root, Signal: signal, At: root.At}
	invalid := integrityAppend(log, admitted)
	if err := invalid.Validate(); !errors.Is(err, ErrInvalidLog) {
		t.Errorf("admission of incomplete signal: %v", err)
	}
	runtime, _ := integrityRuntime(t, &integrityStore{log: invalid})
	if history, err := runtime.History(t.Context(), log.Root); !errors.Is(err, ErrInvalidLog) || len(history.Entries) != 0 {
		t.Errorf("history returned %d entries, error %v", len(history.Entries), err)
	}
	key := controlValue(ParseChildKey("worker"))
	child := controlValue(log.Root.Child(key))
	spawn := controlValue(NewChildStartEffect(ChildSpec{Key: key, ProgramRef: root.Program, Input: root.Input}))
	admitted.Process = child
	lifetime := integrityAppend(log,
		Stepped{Process: log.Root, Step: 1, Transition: controlValue(Yield(0, []Effect{spawn})), At: root.At},
		Spawned{Process: child, Program: root.Program, Position: EffectPosition{Step: 1}, At: root.At}, admitted)
	runtime, _ = integrityRuntime(t, &integrityStore{log: lifetime})
	if _, _, err := runtime.reapedReceipts(t.Context(), child, child, 4); !errors.Is(err, ErrInvalidLog) {
		t.Errorf("receipt reconstruction from incomplete signal: %v", err)
	}
}

func TestSignalReceiptUsesCanonicalPayloadBytes(t *testing.T) {
	id := controlValue(ParseSignalID("wire"))
	for _, signal := range []Signal{
		controlValue(NewSignal(SignalConfig{ID: id, Payload: nullPayload})),
		controlValue(NewSignal(SignalConfig{ID: id, Wait: kernelWait().Key, Payload: controlValue(ParsePayload([]byte(`{"b":["<>&\u2028",true],"a":1.00}`)))})),
	} {
		want := SignalReceipt{ID: signal.ID(), Wait: signal.Wait(), PayloadDigest: ComputeDigest(signal.Payload().JSON())}
		if got := signal.receipt; got != want {
			t.Fatalf("receipt %v, want %v", got, want)
		}
	}
}

func TestSignalIdentitySurvivesConfigurationChangesAndWireRoundTrips(t *testing.T) {
	id := controlValue(ParseSignalID("same"))
	config := SignalConfig{ID: id, Wait: kernelWait().Key, Payload: controlValue(ParsePayload([]byte(`{"n":9007199254740993,"a":"<"}`)))}
	signal := controlValue(NewSignal(config))
	config.ID = controlValue(ParseSignalID("new"))
	config.Wait = WaitKey{}
	config.Payload = nullPayload
	if signal.ID() != id || signal.Wait() != kernelWait().Key || signal.Payload().Equal(config.Payload) {
		t.Fatal("signal retained mutable configuration")
	}
	var decoded Signal
	raw := []byte(`{"payload": {"a":"<", "n":9007199254740993}, "wait":"input", "id":"same"}`)
	if err := jsonv2.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	clear(raw)
	if !signal.equal(decoded) || !signal.Payload().Equal(decoded.Payload()) {
		t.Fatal("canonical identity changed")
	}
	for _, invalid := range []string{`{}`, `{"id":"no-payload"}`, `{"payload":null}`, `{"id":"same","payload":1,"extra":true}`, `{"id":"a","id":"b","payload":0}`} {
		if err := jsonv2.Unmarshal([]byte(invalid), &decoded); err == nil || !signal.equal(decoded) {
			t.Fatalf("invalid signal replaced a delivery: %q, %v", invalid, err)
		}
	}
	for _, changed := range []SignalConfig{
		{ID: id, Payload: signal.Payload()},
		{ID: id, Wait: signal.Wait(), Payload: controlValue(ParsePayload([]byte(`{"n":9007199254740992,"a":"<"}`)))},
	} {
		other := controlValue(NewSignal(changed))
		if err := signal.receipt.confirm(other); !errors.Is(err, ErrSignalConflict) {
			t.Fatalf("changed signal acknowledged: %v", err)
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
			c.Processes[0].Terminal = Termination{output: controlValue(EncodePayload("done"))}
		}},
		{"exit of a live process", func(c *Checkpoint) { c.Processes[0].ExitedAt = c.Processes[0].Started.At }},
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
			checkpoint := Checkpoint{Processes: []ProcessCheckpoint{{Started: started, State: controlValue(NewExecutionState("fixture", started.Input)), Progress: ProcessProgress{CommittedSteps: 1}}}}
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
	for entry, err := range original.Observe(ctx, handle.ID(), 0) {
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

func TestFoldRejectsBrokenStoreContinuity(t *testing.T) {
	log := integrityInitialLog(t)
	extended := integrityAppend(log, Activated{})
	for _, test := range []struct {
		name   string
		change func(*Entry)
	}{
		{"missing position", func(entry *Entry) { entry.LSN++ }},
		{"missing activation", func(entry *Entry) { entry.Epoch++ }},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := &integrityStore{log: log}
			runtime := kernelRuntime(t, Config{Store: store})
			fold := controlValue(runtime.Fold(t.Context(), log.Root, nil))
			store.log = controlValue(extended.Clone())
			test.change(&store.log.Entries[2])
			if err := fold.Advance(t.Context(), nil); !errors.Is(err, ErrInvalidLog) || fold.Head() != 0 {
				t.Fatalf("broken history returned %v at position %d", err, fold.Head())
			}
			if _, err := fold.Inspect(); !errors.Is(err, ErrInvalidLog) {
				t.Fatal("failed fold published a snapshot")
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

func TestSpawnRequiresItsExactCommittedIntent(t *testing.T) {
	log := integrityInitialLog(t)
	root := log.Entries[0].Record.(Started)
	key := controlValue(ParseChildKey("child"))
	process := controlValue(log.Root.Child(key))
	spawned := Spawned{Process: process, Program: root.Program, Position: EffectPosition{Step: 1}, At: root.At}
	if err := integrityAppend(log, spawned).Validate(); !errors.Is(err, ErrInvalidChildStart) {
		t.Fatalf("unrequested spawn: %v", err)
	}
	effect := controlValue(NewChildStartEffect(ChildSpec{Key: key, ProgramRef: root.Program, Input: root.Input}))
	dispatcher := controlValue(NewDispatcherEffect(root.Input, replayNever))
	prepared := integrityAppend(log, Stepped{Process: log.Root, Step: 1, Transition: controlValue(Yield(0, []Effect{effect, dispatcher})), At: root.At})
	successful := integrityAppend(prepared, spawned)
	if err := successful.Validate(); err != nil {
		t.Fatal(err)
	}
	other := treeFixtureProgram(t, kernelRuntime(t, Config{}), 1, false, false, Budget{}).ProgramRef()
	for _, test := range []struct {
		name   string
		change func(*Spawned)
	}{
		{"another key", func(s *Spawned) { s.Process = controlValue(log.Root.Child(controlValue(ParseChildKey("other")))) }},
		{"another program", func(s *Spawned) { s.Program = other }},
		{"dispatcher", func(s *Spawned) { s.Position.Index = 1 }},
		{"absent intent", func(s *Spawned) { s.Position.Step++ }},
		{"root path", func(s *Spawned) { s.Process = log.Root }},
	} {
		t.Run(test.name, func(t *testing.T) {
			changed := spawned
			test.change(&changed)
			if err := integrityAppend(prepared, changed).Validate(); !errors.Is(err, ErrInvalidLog) {
				t.Fatalf("inconsistent child admission: %v", err)
			}
		})
	}
	settled := EffectSettled{ID: spawned.EffectID(), Outcome: controlValue(NewSettlement(SettlementStatusSucceeded, controlValue(EncodePayload(process)))), At: root.At}
	for _, record := range []Record{spawned, settled} {
		if err := integrityAppend(successful, record).Validate(); !errors.Is(err, ErrInvalidLog) {
			t.Fatalf("child started twice: %v", err)
		}
	}
	if err := integrityAppend(prepared, settled).Validate(); !errors.Is(err, ErrInvalidChildStart) {
		t.Fatalf("success without a spawn: %v", err)
	}
}

func TestFrameworkAcknowledgmentRequiresTheCommittedRecipientChange(t *testing.T) {
	log := integrityInitialLog(t)
	parent := log.Entries[0].Record.(Started)
	key := controlValue(ParseChildKey("child"))
	child := Started{Process: controlValue(log.Root.Child(key)), Program: parent.Program, Input: parent.Input, At: parent.At}
	childStart := controlValue(NewChildStartEffect(ChildSpec{Key: key, ProgramRef: child.Program, Input: child.Input}))
	childStarted := integrityAppend(log,
		Stepped{Process: log.Root, Step: 1, Transition: controlValue(Continue(0, childStart)), At: parent.At},
		Spawned{Process: child.Process, Program: child.Program, Position: EffectPosition{Step: 1}, At: parent.At})
	signal := controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("message")), Payload: controlValue(EncodePayload("delivered"))}))
	prepare := func(effect Effect) Log {
		return integrityAppend(childStarted, Stepped{Process: log.Root, Step: 2, Transition: controlValue(Yield(0, []Effect{effect})), At: parent.At})
	}
	receipt := EffectSettled{ID: EffectID{Process: log.Root, Step: 2}, Outcome: appliedSettlement(), At: parent.At}
	sent := prepare(controlValue(NewChildSignalEffect(child.Process, signal)))
	change := SignalAdmitted{Process: child.Process, Signal: signal, At: parent.At}
	if err := integrityAppend(sent, change, receipt).Validate(); err != nil {
		t.Fatal(err)
	}
	if err := integrityAppend(sent, receipt).Validate(); !errors.Is(err, ErrInvalidChildControl) {
		t.Fatalf("send without admission: %v", err)
	}
	different := change
	different.Signal = controlValue(NewSignal(SignalConfig{ID: different.Signal.ID(), Wait: different.Signal.Wait(), Payload: controlValue(EncodePayload("another value"))}))
	if err := integrityAppend(sent, different, receipt).Validate(); !errors.Is(err, ErrInvalidChildControl) {
		t.Fatalf("different signal acknowledged: %v", err)
	}
	null := receipt
	null.Outcome = controlValue(NewSettlement(SettlementStatusSucceeded, nullPayload))
	if err := integrityAppend(sent, change, null).Validate(); !errors.Is(err, ErrInvalidChildControl) {
		t.Fatalf("null acknowledgment: %v", err)
	}
	other := prepare(controlValue(NewChildSignalEffect(log.Root, signal)))
	if err := integrityAppend(other, SignalAdmitted{Process: log.Root, Signal: signal, At: parent.At}, receipt).Validate(); !errors.Is(err, ErrInvalidChildControl) {
		t.Fatalf("unauthorized signal: %v", err)
	}

	requested := prepare(controlValue(NewChildCancelEffect(child.Process, "stop child")))
	canceled := ChildCanceled{Process: child.Process, Position: EffectPosition{Step: 2}, At: parent.At}
	if err := integrityAppend(requested, canceled).Validate(); err != nil {
		t.Fatal(err)
	}
	host := ControlRequested{Process: child.Process, Kind: ControlCancel, Reason: "unrelated", At: parent.At}
	if err := integrityAppend(requested, host, receipt).Validate(); !errors.Is(err, ErrInvalidChildControl) {
		t.Fatalf("unrelated cancellation acknowledged: %v", err)
	}
	if err := integrityAppend(requested, canceled, canceled).Validate(); !errors.Is(err, ErrInvalidChildControl) {
		t.Fatalf("duplicate cancellation: %v", err)
	}
	if err := integrityAppend(sent, canceled).Validate(); !errors.Is(err, ErrInvalidChildControl) {
		t.Fatalf("signal used as cancellation: %v", err)
	}
	foreign := prepare(controlValue(NewChildCancelEffect(log.Root, "wrong parent")))
	if err := integrityAppend(foreign, canceled).Validate(); !errors.Is(err, ErrInvalidChildControl) {
		t.Fatalf("unauthorized cancellation: %v", err)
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
		controlValue(NewChildSignalEffect(child, controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("answer")), Payload: started.Input})))),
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
			process := ProcessCheckpoint{Started: started, Progress: ProcessProgress{CommittedSteps: 1}, Terminal: terminal}
			if exited {
				exit := Exited{Process: log.Root, Termination: terminal, At: started.At}
				log = integrityAppend(log, exit)
				process.ExitedAt = exit.At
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
		func(w *batchWire) { w.Epoch = new(Epoch(1)) },
		func(w *batchWire) { w.Records[1].Body = []byte(`{"epoch":2}`) },
		func(w *batchWire) { w.After = new(LSN(1)) },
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
func (foreignIntegrityRecord) process() ProcessID     { return ProcessID{} }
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
	program := controlValue(Bind[string, string](runtime.Compiler(), BindingConfig{Definition: newTypedFixtureDefinition[string](t, "test.log-integrity"), Revision: "one", Dispatcher: DispatcherFunc(unknownDispatch)}))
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
	effect := controlValue(NewDispatcherEffect(nullPayload, replaySameIdentity))
	order := []uint64{10, 9, 2}
	for _, step := range order {
		id := EffectID{Process: root, Step: step}
		process.prepare(id.Position(), effect, Settlement{}, len(order))
	}
	var steps []uint64
	for _, pending := range process.orderedPending() {
		steps = append(steps, pending.Position.Step)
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

func TestRecoveryCallsOnlyStepsTheProcessCouldStart(t *testing.T) {
	runtime := kernelRuntime(t, Config{})
	var calls int
	yield := controlValue(Yield(0, nil, kernelWait()))
	definition := &boundaryDefinition{descriptor: kernelDescriptor(t, "test.causal_step"), step: func(_ context.Context, turn Turn) (Transition, error) {
		calls++
		return yield, nil
	}}
	program := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: definition, Revision: "one"}))
	root := hostStartID().Root()
	at := time.Unix(1, 0).UTC()
	start := Started{Process: root, Program: program.ProgramRef(), Input: controlValue(EncodePayload(1)), Limits: DefaultTreeLimits(), At: at}
	first := Stepped{Process: root, Step: 1, Transition: yield, At: at}
	later := first
	later.Step = 2
	for _, tc := range []struct {
		name    string
		records []Record
		want    int
	}{
		{"skipped step", []Record{later}, 0},
		{"yield without wakeup", []Record{first, later}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls = 0
			log := integrityAppend(Log{Root: root}, start, Activated{})
			log = integrityAppend(log, tc.records...)
			if err := log.Validate(); !errors.Is(err, ErrInvalidLog) {
				t.Errorf("log admitted an impossible step: %v", err)
			}
			if err := runtime.Restorable(t.Context(), program, log); !errors.Is(err, ErrInvalidLog) || calls != tc.want {
				t.Errorf("restored impossible work: calls=%d want=%d error=%v", calls, tc.want, err)
			}
		})
	}
}

func TestSettlementsAreLocalToTheirProcess(t *testing.T) {
	log := integrityInitialLog(t)
	start := log.Entries[0].Record.(Started)
	key := controlValue(ParseChildKey("worker"))
	child := controlValue(log.Root.Child(key))
	launch := controlValue(NewChildStartEffect(ChildSpec{Key: key, ProgramRef: start.Program, Input: start.Input}))
	dispatch := controlValue(NewDispatcherEffect(start.Input, replaySameIdentity))
	pos := EffectPosition{Step: 1}
	outstanding := integrityAppend(log,
		Stepped{Process: log.Root, Step: 1, Transition: controlValue(Yield(0, []Effect{dispatch, launch})), At: start.At},
		Spawned{Process: child, Program: start.Program, Position: EffectPosition{Step: 1, Index: 1}, At: start.At},
		Stepped{Process: child, Step: 1, Transition: controlValue(Yield(0, []Effect{dispatch})), At: start.At})
	settled := EffectSettled{ID: pos.ID(child), Outcome: controlValue(NewSettlement(SettlementStatusSucceeded, start.Input)), At: start.At}
	after := integrityAppend(outstanding, settled)
	view := controlValue(after.Inspect())
	pending := view.Processes[0].PendingEffects
	if len(pending) != 1 || pending[0].Request.ID() != pos.ID(log.Root) || len(view.Processes[1].PendingEffects) != 0 {
		t.Fatal("child settlement changed the parent's position")
	}
	if err := integrityAppend(after, settled).Validate(); !errors.Is(err, ErrEffectNotPending) {
		t.Fatalf("duplicate child settlement was charged to parent: %v", err)
	}
	settled.ID = pos.ID(log.Root)
	if err := integrityAppend(after, settled).Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestReapedEffectsRetainOneProgramAndCanonicalOrder(t *testing.T) {
	log := integrityInitialLog(t)
	start := log.Entries[0].Record.(Started)
	first := controlValue(ParseChildKey("a"))
	next := controlValue(ParseChildKey("a-"))
	child := controlValue(log.Root.Child(first))
	sibling := controlValue(log.Root.Child(next))
	nested := controlValue(child.Child(controlValue(ParseChildKey("worker"))))
	unknown := func(id ProcessID) ReapedEffects {
		return ReapedEffects{Process: id, Program: start.Program, Effects: []PendingCheckpoint{{
			Position: EffectPosition{Step: 1}, Effect: controlValue(NewDispatcherEffect(start.Input, replayNever)), Outcome: controlValue(NewSettlement(SettlementStatusUnknown, nullPayload)),
		}}}
	}
	cp := Checkpoint{Processes: []ProcessCheckpoint{{
		Started: start, State: controlValue(NewExecutionState("fixture", start.Input)), Progress: ProcessProgress{CommittedSteps: 1, CompletedEffects: 2},
		ReapedChildren: []ReapedChild{
			{Key: first, SpawnLSN: 5, Descendants: 1, Unknown: []ReapedEffects{unknown(child), unknown(nested)}},
			{Key: next, SpawnLSN: 8, Unknown: []ReapedEffects{unknown(sibling)}},
		},
	}}}
	batch := controlValue(NewBatch(log.Root, 1, 19, cp))
	rt, _ := integrityRuntime(t, NewMemoryStore())
	other := controlValue(Bind[string, string](rt.Compiler(), BindingConfig{Definition: newTypedFixtureDefinition[string](t, "test.alternate"), Revision: "two"}))
	for _, test := range []struct {
		name   string
		change func(*ReapedChild)
	}{
		{"another program on the same process", func(r *ReapedChild) {
			r.Unknown[1].Process = child
			r.Unknown[1].Program = other.ProgramRef()
			r.Unknown[1].Effects[0].Position.Index = 1
		}},
		{"repeated position", func(r *ReapedChild) { r.Unknown[0].Effects = append(r.Unknown[0].Effects, r.Unknown[0].Effects[0]) }},
		{"empty evidence", func(r *ReapedChild) { r.Unknown[0].Effects = nil }},
		{"no outcome", func(r *ReapedChild) { r.Unknown[0].Effects[0].Outcome = Settlement{} }},
		{"foreign subtree", func(r *ReapedChild) { r.Unknown[1].Process = sibling }},
		{"uncounted ancestor", func(r *ReapedChild) { r.Unknown[1].Process = controlValue(nested.Child(first)) }},
		{"ungranted capability", func(r *ReapedChild) {
			policy := EffectPolicy{Replay: ReplayPolicyNever, RequiredCapabilities: controlValue(NewCapabilitySet(controlValue(ParseCapability("test.external"))))}
			r.Unknown[0].Effects[0].Effect = controlValue(NewDispatcherEffect(start.Input, policy))
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			invalid := batch.Entries()[0].Record.(Checkpoint)
			test.change(&invalid.Processes[0].ReapedChildren[0])
			assertCheckpointRejected(t, log.Root, invalid)
		})
	}
	// Neither the input nor a previous reader owns the frozen groups.
	cp.Processes[0].ReapedChildren[0].Unknown[0].Effects[0] = PendingCheckpoint{}
	cut := Log{Root: log.Root, Entries: batch.Entries()}
	got := controlValue(cut.Inspect()).Processes[0].ReapedUnknown
	want := []ProcessID{child, sibling, nested}
	if len(got) != len(want) {
		t.Fatalf("reaped %d effects, want %d", len(got), len(want))
	}
	for i, pending := range got {
		if pending.Request.ID().Process != want[i] || pending.Request.ProgramRef() != start.Program || pending.Outcome.Status() != SettlementStatusUnknown {
			t.Fatalf("effect %d attributed to %v", i, pending)
		}
	}
}

func TestStoredAndTypedEntryRequireTheSameWriterCoordinate(t *testing.T) {
	log := integrityInitialLog(t)
	wire := controlValue(jsonv2.Marshal(log.Entries[0]))
	var stored EncodedEntry
	if err := jsonv2.Unmarshal(wire, &stored); err != nil {
		t.Fatal(err)
	}
	if got := controlValue(stored.Decode()); got.Epoch != 0 || !bytes.Equal(controlValue(jsonv2.Marshal(got)), wire) {
		t.Fatalf("stored entry lost its initial epoch: %+v", got)
	}

	previous := log.Entries[1]
	retained := controlValue(jsonv2.Marshal(previous))
	if err := jsonv2.Unmarshal(retained, &stored); err != nil {
		t.Fatal(err)
	}
	permissive := jsonv2.JoinOptions(jsontext.AllowDuplicateNames(true), jsonv2.MatchCaseInsensitiveNames(true), jsonv2.StringifyNumbers(true))
	for _, replacement := range []string{
		``, `"epoch":null,`, `"epoch":0,"other":1,`, `"epoch":0,"epoch":0,`, `"Epoch":0,`, `"epoch":"0",`,
	} {
		bad := bytes.Replace(wire, []byte(`"epoch":0,`), []byte(replacement), 1)
		for _, receiver := range []any{&previous, &stored} {
			if err := jsonv2.Unmarshal(bad, receiver, permissive); err == nil {
				t.Fatalf("%T accepted %s", receiver, bad)
			}
			if !bytes.Equal(controlValue(jsonv2.Marshal(receiver)), retained) {
				t.Fatalf("failed decode changed %T", receiver)
			}
		}
	}
}
