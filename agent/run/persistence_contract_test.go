package run

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"math"
	"testing"
)

func TestCheckpointWireRejectsCompetingAccounting(t *testing.T) {
	log := integrityInitialLog(t)
	parent := log.Entries[0].Record.(Started)
	child := ReapedChild{Key: must(ParseChildKey("past")), SpawnLSN: 5}
	state := must(NewExecutionState("fixture", parent.Input))
	cut := Checkpoint{Processes: []ProcessCheckpoint{{Started: parent, State: state, Progress: ProcessProgress{CommittedSteps: 1, CompletedEffects: 1}, ReapedChildren: []ReapedChild{child}, Pending: []EffectCheckpoint{{Position: EffectPosition{Step: 1}, Effect: must(NewDispatcherEffect(nullPayload, replayNever))}}}}}
	kind, encoded, err := EncodeRecord(cut)
	if err != nil {
		t.Fatal(err)
	}
	for _, edit := range []struct{ from, to string }{
		{`"processes":`, `"started_processes":9,"processes":`},
		{`"started":{`, `"allocated":{"steps":9},"started":{`},
		{`"spawn_lsn":5,"budget":`, `"spawn_lsn":5,"missing_budget":`},
		{`,"descendants":0`, ``},
		{`"reaped_children":`, `"children":`},
		{`"progress":{`, `"progress":{"accepted_messages":501,`},
		{`"progress":{`, `"progress":{"prepared_effects":3,`},
		{`"progress":{`, `"usage":{},"progress":{`},
		{`"prior_receipts":`, `"receipts":[],"prior_receipts":`},
	} {
		changed := bytes.Replace(encoded, []byte(edit.from), []byte(edit.to), 1)
		if bytes.Equal(encoded, changed) {
			t.Fatalf("missing encoded field %s", edit.from)
		}
		if _, err := DecodeRecord(kind, changed); !errors.Is(err, ErrInvalidLog) {
			t.Fatalf("invalid accounting admitted after changing %s: %v", edit.from, err)
		}
	}
}

func TestCheckpointRequiresEveryRecoveryMember(t *testing.T) {
	log := integrityInitialLog(t)
	start := log.Entries[0].Record.(Started)
	start.Budget.Steps = NewQuota(7)
	state := must(NewExecutionState("fixture", start.Input))
	cut := Checkpoint{Processes: []ProcessCheckpoint{{
		Started:  start,
		State:    state,
		Progress: ProcessProgress{CommittedSteps: 3},
		Paused:   true,
		Yielded:  true,
		Waits:    []WaitCheckpoint{{Wait: kernelWait(), Pending: true}},
	}}}
	kind, encoded, err := EncodeRecord(cut)
	if err != nil {
		t.Fatal(err)
	}
	for _, group := range []struct {
		container string
		fields    []string
	}{
		{"started", []string{"budget", "capabilities"}},
		{"process", []string{"inbox", "prior_receipts", "reaped_children", "waits", "pending", "progress", "paused", "yielded"}},
		{"wait", []string{"pending"}},
		{"progress", []string{"committed_steps", "completed_effects"}},
	} {
		for _, field := range group.fields {
			t.Run(group.container+"/"+field, func(t *testing.T) {
				var object map[string]any
				if err := jsonv2.Unmarshal(encoded, &object); err != nil {
					t.Fatal(err)
				}
				process := object["processes"].([]any)[0].(map[string]any)
				members := process
				switch group.container {
				case "started":
					members = process["started"].(map[string]any)
				case "progress":
					members = process["progress"].(map[string]any)
				case "wait":
					members = process["waits"].([]any)[0].(map[string]any)
				}
				delete(members, field)
				if group.container == "started" {
					if _, err := DecodeRecord(RecordKindStarted, must(jsonv2.Marshal(members))); !errors.Is(err, ErrInvalidLog) {
						t.Fatalf("standalone start admitted missing %s: %v", field, err)
					}
				}
				if _, err := DecodeRecord(kind, must(jsonv2.Marshal(object))); !errors.Is(err, ErrInvalidLog) {
					t.Fatalf("missing %s admitted: %v", field, err)
				}
				members[field] = nil
				if _, err := DecodeRecord(kind, must(jsonv2.Marshal(object))); !errors.Is(err, ErrInvalidLog) {
					t.Fatalf("null %s admitted: %v", field, err)
				}
			})
		}
	}
}

func TestDurableRecordCodecsPreserveRuntimeHistories(t *testing.T) {
	for _, scenario := range []string{"child reaped", "answered wait", "execution rejected"} {
		t.Run(scenario, func(t *testing.T) {
			store := NewMemoryStore()
			runtime := kernelRuntime(t, Config{Store: store, CheckpointInterval: 1})
			var program Program[int, int]
			switch scenario {
			case "child reaped":
				program = treeFixtureProgram(t, runtime, 1, false, false, Budget{})
			case "answered wait":
				program = lifecycleEchoProgram(t, runtime, "test.wire_wait")
			case "execution rejected":
				definition := &boundaryDefinition{descriptor: kernelDescriptor(t, "test.wire_rejection"), step: func(context.Context, Turn) (Transition, error) { return Transition{}, nil }}
				program = must(runtime.Build().Bind[int, int](BindingConfig{Definition: definition, Revision: "one"}))
			}
			handle := must(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
			ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
			defer cancel()
			if scenario == "answered wait" {
				waitForKernelStep(t, ctx, handle, 1)
				if err := handle.Pause(ctx, "hold before answer"); err != nil {
					t.Fatal(err)
				}
				if err := handle.Answer(ctx, kernelWait().Key.ID(handle.ID()), 42); err != nil {
					t.Fatal(err)
				}
				if err := handle.Resume(ctx); err != nil {
					t.Fatal(err)
				}
			}
			result := must(handle.Await(ctx))
			log, _, err := store.Load(ctx, handle.ID())
			if err != nil {
				t.Fatal(err)
			}
			encoded := must(jsonv2.Marshal(log))
			var restored Log
			if err := jsonv2.Unmarshal(encoded, &restored); err != nil || restored.Validate() != nil || !bytes.Equal(encoded, must(jsonv2.Marshal(restored))) {
				t.Fatalf("runtime history changed at the storage wire boundary: %v", err)
			}
			inspection := must(restored.Inspect())
			process, found := inspection.Process(handle.ID())
			if !found || !process.Termination.equal(result.Termination()) || process.Usage != result.Usage() || !process.StartedAt.Equal(result.StartedAt()) || !process.FinishedAt.Equal(result.FinishedAt()) {
				t.Fatal("wire restoration changed terminal evidence")
			}
			if scenario == "answered wait" {
				reader := kernelRuntime(t, Config{Store: &integrityStore{log: restored}})
				if err := reader.Process(handle.ID()).Answer(ctx, kernelWait().Key.ID(handle.ID()), 42); err != nil {
					t.Fatalf("wire restoration lost the answer receipt: %v", err)
				}
			}
		})
	}
}

func TestLogEnvelopeRejectsSplicedOrIncompleteHistory(t *testing.T) {
	valid := integrityInitialLog(t)
	otherRoot := hostStartID().Root()
	for _, test := range []struct {
		name   string
		mutate func(*Log)
	}{
		{"absent root", func(log *Log) { log.Root = ProcessID{} }},
		{"child as root", func(log *Log) { log.Root = must(log.Root.Child(must(ParseChildKey("child")))) }},
		{"empty history", func(log *Log) { log.Entries = nil }},
		{"unactivated start", func(log *Log) { log.Entries = log.Entries[:1] }},
		{"foreign root declaration", func(log *Log) {
			value := log.Entries[0].Record.(Started)
			value.Process = otherRoot
			log.Entries[0].Record = value
		}},
		{"missing started record", func(log *Log) { log.Entries[0].Record = newActivation() }},
		{"first epoch skipped", func(log *Log) { log.Entries[1].Epoch = 2 }},
		{"first activation replaced", func(log *Log) {
			log.Entries[1].Record = Stepped{Process: log.Root, Step: 1, Transition: must(Continue()), At: recordedNow()}
		}},
		{"LSN gap", func(log *Log) { log.Entries[1].LSN++ }},
		{"unadvanced epoch", func(log *Log) {
			*log = integrityAppend(*log, newActivation(), newActivation())
			log.Entries[3].Epoch--
		}},
		{"absent record", func(log *Log) { log.Entries[1].Record = nil }},
		{"activation jump", func(log *Log) {
			pause := ControlRequested{Process: log.Root, Kind: ControlKindPause, Reason: "pause for recovery", At: recordedNow()}
			*log = integrityAppend(*log, pause, newActivation())
			log.Entries[3].Epoch++
		}},
		{"foreign process fact", func(log *Log) {
			*log = integrityAppend(*log, ExecutionFailed{Process: otherRoot, Failure: NewFailureClassification(FailureKindExecution, "test.failure").Failure("failed"), At: log.Entries[0].Record.(Started).At})
		}},
		{"invalid resolved limits", func(log *Log) {
			value := log.Entries[0].Record.(Started)
			value.Limits.MaxDepth = 0
			log.Entries[0].Record = value
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			log := must(valid.Clone())
			test.mutate(&log)
			if err := log.Validate(); err == nil {
				t.Fatal("invalid durable envelope was accepted")
			}
			if inspection, err := log.Inspect(); err == nil || len(inspection.Processes) != 0 {
				t.Fatal("invalid history became a public read model")
			}
			reader := kernelRuntime(t, Config{Store: &integrityStore{log: log}})
			if history, err := reader.History(t.Context(), log.Root); err == nil || len(history.Entries) != 0 {
				t.Fatalf("invalid history published %d entries: %v", len(history.Entries), err)
			}
			if cloned, err := log.Clone(); err == nil || cloned.Head() != 0 {
				t.Fatal("invalid history was reissued as an owned log")
			}
		})
	}
	if (Log{}).Head() != 0 || (Log{}).Epoch() != 0 {
		t.Fatal("absent history advertised committed progress")
	}
}

func TestBatchWirePreservesWriterCoordinatesAndExactRetry(t *testing.T) {
	log := integrityInitialLog(t)
	started := log.Entries[0].Record.(Started)
	initial := must(NewBatch(log.Root, 0, 0, started, newActivation()))
	signal := SignalAdmitted{Process: log.Root, Signal: must(NewSignal(SignalConfig{ID: must(ParseSignalID("request")), Payload: started.Input})), At: started.At}
	for _, batch := range []Batch{
		initial,
		must(NewBatch(log.Root, 1, 2, signal)),
		must(NewBatch(log.Root, 1, 3, newActivation())),
	} {
		wire := must(jsonv2.Marshal(batch))
		var restored Batch
		if err := jsonv2.Unmarshal(wire, &restored); err != nil || !bytes.Equal(wire, must(jsonv2.Marshal(restored))) {
			t.Fatalf("batch changed across persistence: %s %v", wire, err)
		}
		entries := restored.EncodedEntries()
		head := entries[len(entries)-1]
		total := 0
		for _, entry := range entries {
			if entry.Kind == RecordKindActivated && entry.Epoch != batch.Epoch()+1 {
				t.Fatalf("activation must derive the next epoch from the writer: %+v", entry)
			}
			total += len(entry.Body)
		}
		if restored.RecordBytes() != total || head.LSN != restored.Head() {
			t.Fatalf("commit coordinates changed: bytes=%d head=%d", restored.RecordBytes(), restored.Head())
		}
		if retry, err := restored.Admit(head.Epoch, head.LSN, entries); err != nil || !retry {
			t.Fatalf("exact acknowledgment retry failed: retry=%t error=%v", retry, err)
		}
	}
	foreign := signal
	foreign.Process = hostStartID().Root()
	var absent *Started
	for _, sample := range []struct {
		epoch   Epoch
		after   LSN
		records []Record
	}{
		{0, 0, nil},
		{0, 0, []Record{signal}},
		{0, 0, []Record{started}},
		{1, 0, []Record{started, newActivation()}},
		{0, 0, []Record{started, signal}},
		{1, 2, []Record{foreign}},
		{2, 2, []Record{newActivation()}},
		{1, 2, []Record{newActivation(), newActivation()}},
		{1, 2, []Record{signal, absent}},
		{1, 2, []Record{signal, newActivation()}},
		{Epoch(math.MaxUint64), 2, []Record{newActivation()}},
		{1, LSN(math.MaxUint64), []Record{signal}},
	} {
		batch, err := NewBatch(log.Root, sample.epoch, sample.after, sample.records...)
		if err == nil || batch.Valid() || len(batch.Entries()) != 0 {
			t.Fatalf("invalid batch admitted: %+v", sample)
		}
		if _, err := batch.Admit(sample.epoch, sample.after, nil); !errors.Is(err, ErrInvalidLog) {
			t.Fatalf("writer admission bypassed batch validity: %v", err)
		}
	}
}

func TestRetryComparesTheEntireStoredRange(t *testing.T) {
	log := integrityInitialLog(t)
	started := log.Entries[0].Record.(Started)
	pause := ControlRequested{Process: log.Root, Kind: ControlKindPause, Reason: "hold", At: started.At}
	resume := ControlRequested{Process: log.Root, Kind: ControlKindResume, At: started.At}
	for _, writer := range []struct {
		name  string
		batch Batch
		want  error
	}{
		{"creation", must(NewBatch(log.Root, 0, 0, started, newActivation())), ErrEpochConflict},
		{"append", must(NewBatch(log.Root, 1, 2, pause, resume)), ErrPositionConflict},
	} {
		batch := writer.batch
		for _, test := range []struct {
			name string
			edit func([]EncodedEntry)
		}{
			{"position", func(entries []EncodedEntry) { entries[0].LSN++ }},
			{"epoch", func(entries []EncodedEntry) { entries[1].Epoch++ }},
			{"kind", func(entries []EncodedEntry) { entries[0].Kind = RecordKindExited }},
			{"equivalent JSON", func(entries []EncodedEntry) { entries[1].Body = append(entries[1].Body, ' ') }},
		} {
			t.Run(writer.name+" "+test.name, func(t *testing.T) {
				entries := batch.EncodedEntries()
				test.edit(entries)
				if retry, err := batch.Admit(1, batch.Head(), entries); !errors.Is(err, writer.want) || retry {
					t.Fatalf("mismatched range: retry=%t error=%v", retry, err)
				}
			})
		}
		for _, head := range []LSN{batch.After() + 1, batch.Head()} {
			if retry, err := batch.Admit(1, head, batch.EncodedEntries()[:1]); !errors.Is(err, writer.want) || retry {
				t.Fatalf("partial write at %d acknowledged: retry=%t error=%v", head, retry, err)
			}
		}
	}
}

func TestOnlyTheWriterThatActivatedMayRetryIt(t *testing.T) {
	root := integrityInitialLog(t).Root
	first, rival := must(NewBatch(root, 1, 2, newActivation())), must(NewBatch(root, 1, 2, newActivation()))
	for _, test := range []struct {
		name  string
		batch Batch
		retry bool
		want  error
	}{
		{"its own acknowledgment", first, true, nil},
		{"another writer at the same position", rival, false, ErrEpochConflict},
	} {
		t.Run(test.name, func(t *testing.T) {
			if retry, err := test.batch.Admit(2, 3, first.EncodedEntries()); retry != test.retry || !errors.Is(err, test.want) {
				t.Fatalf("retry=%t error=%v", retry, err)
			}
		})
	}
}

func TestLogRejectsFactsWithoutTheirOwningProcess(t *testing.T) {
	log := integrityInitialLog(t)
	started := log.Entries[0].Record.(Started)
	missing := must(log.Root.Child(must(ParseChildKey("missing"))))
	id := EffectID{Process: missing, Step: 1}
	failure := NewFailureClassification(FailureKindExecution, "test.failure").Failure("missing process")
	for _, record := range []Record{
		SignalAdmitted{Process: missing, Signal: must(NewSignal(SignalConfig{ID: must(ParseSignalID("signal")), Payload: started.Input})), At: started.At},
		Stepped{Process: missing, Step: 1, Transition: must(Continue()), At: recordedNow()},
		EffectSettled{ID: id, Outcome: must(NewSettlement(SettlementStatusSucceeded, started.Input)), At: started.At},
		Exited{Process: missing, Termination: Termination{output: started.Input}, At: started.At},
		ExecutionFailed{Process: missing, Failure: failure, At: started.At},
		ControlRequested{Process: missing, Kind: ControlKindPause, Reason: "pause", At: started.At},
	} {
		if _, _, err := EncodeRecord(record); err != nil {
			t.Fatalf("record must have a valid envelope: %T %v", record, err)
		}
		if err := integrityAppend(log, record).Validate(); !errors.Is(err, ErrInvalidLog) {
			t.Fatalf("%T advanced an absent process: %v", record, err)
		}
	}
}

func TestLogRejectsProgressThatDoesNotFollowItsPrefix(t *testing.T) {
	log := integrityInitialLog(t)
	started := log.Entries[0].Record.(Started)
	signal := SignalAdmitted{Process: log.Root, Signal: must(NewSignal(SignalConfig{ID: must(ParseSignalID("signal")), Payload: started.Input})), At: started.At}
	conflict := signal
	conflict.Signal = must(NewSignal(SignalConfig{ID: conflict.Signal.ID(), Wait: conflict.Signal.Wait(), Payload: must(EncodePayload("changed"))}))
	escalated := must(NewDispatcherEffect(started.Input, EffectPolicy{Replay: ReplayPolicyNever, RequiredCapabilities: must(NewCapabilitySet(must(ParseCapability("files.write"))))}))
	complete := Stepped{Process: log.Root, Step: 1, Transition: must(Complete(started.Input)), At: recordedNow()}
	failure := ExecutionFailed{Process: log.Root, Failure: NewFailureClassification(FailureKindExecution, "test.failure").Failure("rejected"), At: started.At}
	pause := ControlRequested{Process: log.Root, Kind: ControlKindPause, Reason: "hold", At: started.At}
	resume := ControlRequested{Process: log.Root, Kind: ControlKindResume, At: started.At}
	for _, test := range []struct {
		name    string
		records []Record
	}{
		{"repeated start", []Record{started}},
		{"repeated signal", []Record{signal, signal}},
		{"conflicting signal", []Record{signal, conflict}},
		{"signal after terminal intent", []Record{complete, signal}},
		{"step skipped", []Record{Stepped{Process: log.Root, Step: 2, Transition: must(Continue()), At: recordedNow()}}},
		{"message never delivered", []Record{Stepped{Process: log.Root, Step: 1, Messages: 1, Transition: must(Continue()), At: recordedNow()}}},
		{"effect exceeds capabilities", []Record{Stepped{Process: log.Root, Step: 1, Transition: must(Yield([]Effect{escalated})), At: recordedNow()}}},
		{"failure after terminal intent", []Record{complete, failure}},
		{"repeated failure", []Record{failure, failure}},
		{"repeated pause", []Record{pause, pause}},
		{"resume without pause", []Record{resume}},
		{"repeated resume", []Record{pause, resume, resume}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := integrityAppend(log, test.records...).Validate(); !errors.Is(err, ErrInvalidLog) {
				t.Fatalf("contradictory progress became committed evidence: %v", err)
			}
		})
	}
}

func TestRecoveredLogCannotExceedItsAcceptedByteLimits(t *testing.T) {
	for _, checkpointLimit := range []bool{false, true} {
		log := integrityInitialLog(t)
		started := log.Entries[0].Record.(Started)
		if checkpointLimit {
			started.Limits.MaxCheckpointBytes = NewQuota(1)
		} else {
			started.Limits.MaxRecordBytes = NewQuota(1)
		}
		log.Entries[0].Record = started
		log = integrityAppend(log, Checkpoint{Processes: []ProcessCheckpoint{{Started: started}}})
		if err := log.Validate(); !errors.Is(err, ErrResourceLimitExceeded) {
			t.Fatalf("accepted limits did not bound recovered history: %v", err)
		}
		store := &integrityStore{log: log}
		runtime, program := integrityRuntime(t, store)
		if history, err := runtime.History(t.Context(), log.Root); !errors.Is(err, ErrResourceLimitExceeded) || history.Head() != 0 {
			t.Fatalf("over-budget history published through %d: %v", history.Head(), err)
		}
		if _, err := runtime.Recover(t.Context(), program, log.Root); !errors.Is(err, ErrResourceLimitExceeded) || store.appends != 0 {
			t.Fatalf("oversized log acquired a new writer: error=%v appends=%d", err, store.appends)
		}
	}
}

func TestPersistedAnswersCannotInventOrReuseAWait(t *testing.T) {
	log := integrityInitialLog(t)
	started := log.Entries[0].Record.(Started)
	wait := kernelWait()
	wait.MaxAnswerBytes = 2
	yield := Stepped{Process: log.Root, Step: 1, Transition: must(Yield(nil, wait)), At: recordedNow()}
	answer := SignalAdmitted{Process: log.Root, Signal: must(answerSignal(wait.Key, must(EncodePayload(1)))), At: started.At}
	for _, test := range []struct {
		name    string
		records []Record
	}{
		{"wait never declared", []Record{answer}},
		{"answer exceeds byte limit", []Record{yield, SignalAdmitted{Process: log.Root, Signal: must(answerSignal(wait.Key, must(EncodePayload(100)))), At: started.At}}},
		{"answer violates schema", []Record{yield, SignalAdmitted{Process: log.Root, Signal: must(answerSignal(wait.Key, must(EncodePayload("")))), At: started.At}}},
		{"answered wait reused", []Record{yield, answer, Stepped{Process: log.Root, Step: 2, Messages: 1, Transition: must(Yield(nil, wait)), At: recordedNow()}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := integrityAppend(log, test.records...).Validate(); !errors.Is(err, ErrInvalidLog) {
				t.Fatalf("persisted answer escaped its admitted wait: %v", err)
			}
		})
	}
}

func TestPersistedWorkCannotSpendUnfundedBudgets(t *testing.T) {
	for _, budget := range []Budget{{Steps: NewQuota(0)}, {Effects: NewQuota(0)}, {Messages: NewQuota(0)}} {
		log := integrityInitialLog(t)
		started := log.Entries[0].Record.(Started)
		started.Budget = budget
		log.Entries[0].Record = started
		effect := must(NewDispatcherEffect(started.Input, replayNever))
		step := Stepped{Process: log.Root, Step: 1, Transition: must(Yield([]Effect{effect})), At: recordedNow()}
		if err := integrityAppend(log, step).Validate(); !errors.Is(err, ErrResourceLimitExceeded) {
			t.Fatalf("persisted work escaped accepted budgets: %+v %v", budget, err)
		}
		if budget.Messages.limited {
			signal := SignalAdmitted{Process: log.Root, Signal: must(NewSignal(SignalConfig{ID: must(ParseSignalID("unfunded")), Payload: started.Input})), At: started.At}
			if err := integrityAppend(log, signal).Validate(); !errors.Is(err, ErrResourceLimitExceeded) {
				t.Fatalf("persisted input created an unfunded message: %v", err)
			}
		}
	}
}

func TestCheckpointWireRequiresRecoverableProcessMaterialization(t *testing.T) {
	started := integrityInitialLog(t).Entries[0].Record.(Started)
	for _, checkpoint := range []Checkpoint{
		{},
		{Processes: []ProcessCheckpoint{{Started: started, Progress: ProcessProgress{CommittedSteps: 1}}}},
		{Processes: []ProcessCheckpoint{{State: must(NewExecutionState("fixture", 0))}}},
	} {
		if _, _, err := EncodeRecord(checkpoint); !errors.Is(err, ErrInvalidLog) {
			t.Fatalf("unrecoverable checkpoint encoded as committed state: %v", err)
		}
	}
}

func TestEntryWriterFailureLeavesTheRecordValid(t *testing.T) {
	reader, writer := io.Pipe()
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	err := jsonv2.MarshalWrite(writer, integrityInitialLog(t).Entries[0])
	if !errors.Is(err, io.ErrClosedPipe) || errors.Is(err, ErrInvalidLog) {
		t.Fatalf("writing a valid record to a closed pipe: %v", err)
	}
}

func TestTransportPreservesExactRecordsAndRetryIdentity(t *testing.T) {
	log := integrityInitialLog(t)
	started := log.Entries[0].Record.(Started)
	started.Input = must(ParsePayload([]byte(`[9007199254740993,1e1000,-0,1.0000000000000001]`)))
	batch := must(NewBatch(log.Root, 0, 0, started, newActivation()))
	stored := batch.EncodedEntries()
	normalize := jsonv2.JoinOptions(jsontext.CanonicalizeRawInts(true), jsontext.CanonicalizeRawFloats(true), jsonv2.OmitZeroStructFields(true), jsonv2.StringifyNumbers(true))
	for _, value := range []any{started.Input, must(NewExecutionState("worker", started.Input)), batch.Entries()[0], stored[0], batch} {
		encoded := must(jsonv2.Marshal(value, normalize))
		if !bytes.Equal(encoded, must(jsonv2.Marshal(value))) || !bytes.Contains(encoded, started.Input.JSON()) {
			t.Fatalf("%T changed the stored facts: %s", value, encoded)
		}
	}
	var retry Batch
	if err := jsonv2.Unmarshal(must(jsonv2.Marshal(batch, normalize)), &retry); err != nil {
		t.Fatal(err)
	}
	if same, err := retry.Admit(1, batch.Head(), stored); err != nil || !same {
		t.Fatalf("transport changed the retry: %v, %v", same, err)
	}
}
