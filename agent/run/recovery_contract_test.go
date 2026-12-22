package run

import (
	"context"
	"errors"
	"iter"
	"testing"
)

type dynamicChildDefinition struct {
	descriptor Descriptor
	child      ProgramRef
}

type recoveryResolver func(ProgramRef) (Program[Payload, Payload], error)

func (r recoveryResolver) Resolve(reference ProgramRef) (Program[Payload, Payload], error) {
	return r(reference)
}

func (d *dynamicChildDefinition) Descriptor() Descriptor { return d.descriptor }

func (d *dynamicChildDefinition) Start(Payload) (Execution, error) {
	return &dynamicChildExecution{definition: d}, nil
}

func (d *dynamicChildDefinition) Restore(_ context.Context, point RestorePoint) (Execution, error) {
	exited, err := point.State.Decode[bool]("test.dynamic_child")
	if err != nil {
		return nil, err
	}
	return &dynamicChildExecution{definition: d, exited: exited}, nil
}

type dynamicChildExecution struct {
	definition *dynamicChildDefinition
	exited     bool
}

func (d *dynamicChildExecution) Snapshot() (ExecutionState, error) {
	return NewExecutionState("test.dynamic_child", d.exited)
}

func (d *dynamicChildExecution) Step(_ context.Context, turn Turn) (Transition, error) {
	if turn.Step == 1 {
		childStart := controlValue(NewChildStartEffect(ChildSpec{Key: controlValue(ParseChildKey("temporary")), ProgramRef: d.definition.child, Input: controlValue(EncodePayload(0)), Budget: Budget{Steps: NewQuota(8)}}))
		return Yield(0, []Effect{childStart})
	}
	for _, message := range turn.Messages.All {
		switch value := message.(type) {
		case Exit:
			d.exited = true
		case Signal:
			return Complete(uint32(turn.Messages.Len()), value.Payload())
		}
	}
	if d.exited {
		return Yield(uint32(turn.Messages.Len()), nil, kernelWait())
	}
	return Yield(uint32(turn.Messages.Len()), nil)
}

func TestRecoveryRebindsSharedStaticChildren(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	bind := func(runtime *Runtime, dispatcher Dispatcher) Program[int, int] {
		child := lifecycleCallProgram(t, runtime, replaySameIdentity, dispatcher)
		return treeFixtureParent(t, runtime, false, Budget{}, child.Erase(), child.Erase())
	}
	store := NewMemoryStore()
	runtime := kernelRuntime(t, Config{Store: store, CheckpointInterval: 1})
	program := bind(runtime, DispatcherFunc(func(context.Context, EffectRequest, DeltaEmitter) (Settlement, error) {
		return NewSettlement(SettlementStatusUnknown, nullPayload)
	}))
	handle := controlValue(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
	var pending []EffectID
	// Settlements may commit while a parent Step still holds up the checkpoint.
	var checkpointed bool
	for entry, err := range runtime.Observe(ctx, handle.ID(), 0) {
		if err != nil {
			t.Fatal(err)
		}
		switch record := entry.Record.(type) {
		case Checkpoint:
			checkpointed = len(record.Processes) == 3
		case EffectSettled:
			if record.Outcome.Status() == SettlementStatusUnknown {
				pending = append(pending, record.ID)
			}
		}
		if checkpointed && len(pending) == 2 {
			break
		}
	}
	if err := runtime.Close(ctx); err != nil {
		t.Fatal(err)
	}
	cut, found, err := store.Load(ctx, handle.ID())
	if err != nil || !found {
		t.Fatalf("load recovery log: found=%t err=%v", found, err)
	}
	if checkpoint, ok := cut.Entries[0].Record.(Checkpoint); !ok || len(checkpoint.Processes) != 3 {
		t.Fatal("expected a checkpoint retaining both children")
	}
	replacement := kernelRuntime(t, Config{Store: store})
	var journal dispatchJournal
	rebuilt := bind(replacement, succeedingDispatcher(&journal))
	history := controlValue(replacement.History(ctx, handle.ID()))
	if err := replacement.Restorable(ctx, rebuilt, history); err != nil {
		t.Fatalf("replay with fresh bindings: %v", err)
	}
	recovered := controlValue(replacement.Recover(ctx, rebuilt, handle.ID()))
	for _, id := range pending {
		if err := recovered.ReplayUnknownEffect(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	result := controlValue(recovered.Await(ctx))
	if exits := controlValue(result.Output()); exits != 2 || len(journal.snapshot()) != 2 {
		t.Fatalf("recovered exits=%d, fresh dispatches=%v", exits, journal.snapshot())
	}
}

func TestCheckpointRecoveryDoesNotRequireReapedProgramImplementations(t *testing.T) {
	store := NewMemoryStore()
	var child Program[int, int]
	runtime := kernelRuntime(t, Config{Store: store, CheckpointInterval: 1, Budget: Budget{Steps: NewQuota(20)}, TreeLimits: TreeLimits{MaxTreeProcesses: NewQuota(3)}, ProgramResolver: recoveryResolver(func(reference ProgramRef) (Program[Payload, Payload], error) {
		if reference != child.ProgramRef() {
			return Program[Payload, Payload]{}, ErrInvalidProgram
		}
		return child.Erase(), nil
	})})
	// The grandchild outlives its first Step, so one checkpoint retains it.
	grandchild := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: &boundaryDefinition{descriptor: kernelDescriptor(t, "test.grandchild"), step: func(_ context.Context, turn Turn) (Transition, error) {
		if turn.Step == 1 {
			return Continue(0)
		}
		return Complete(0, controlValue(EncodePayload(0)))
	}}, Revision: "one"}))
	child = treeFixtureParent(t, runtime, false, Budget{Steps: NewQuota(2)}, grandchild.Erase())
	definition := &dynamicChildDefinition{descriptor: kernelDescriptor(t, "test.dynamic_parent"), child: child.ProgramRef()}
	program := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: definition, Revision: "one", Configuration: definition.child}))
	handle := controlValue(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	var cut LSN
	starts := make(map[ProcessID]LSN)
	var observedChildren int
	for entry, err := range runtime.Observe(ctx, handle.ID(), 0) {
		if err != nil {
			t.Fatal(err)
		}
		if start, ok := entry.Record.(Spawned); ok {
			starts[start.Process] = entry.LSN
		}
		checkpoint, ok := entry.Record.(Checkpoint)
		if !ok {
			continue
		}
		for _, member := range checkpoint.Processes[1:] {
			if member.SpawnLSN == 0 || member.SpawnLSN != starts[member.Started.Process] {
				t.Fatalf("child %s owns spawn %d, recorded at %d", member.Started.Process, member.SpawnLSN, starts[member.Started.Process])
			}
		}
		observedChildren = max(observedChildren, len(checkpoint.Processes)-1)
		if len(checkpoint.Processes) != 1 || len(checkpoint.Processes[0].Waits) == 0 {
			continue
		}
		children := checkpoint.Processes[0].ReapedChildren
		if len(children) != 1 || children[0].Descendants != 1 || children[0].SpawnLSN != starts[controlValue(handle.ID().Child(children[0].Key))] {
			t.Fatalf("missing reaped grandchild: %+v", children)
		}
		kind, encoded, err := EncodeRecord(checkpoint)
		if err != nil {
			t.Fatal(err)
		}
		entry.Record = controlValue(DecodeRecord(kind, encoded))
		restored := controlValue((Log{Root: handle.ID(), Entries: []Entry{entry}}).fold(nil))
		if restored.startedProcesses != 3 || restored.rootProcess.allocated.Steps != 8 {
			t.Fatalf("restored processes=%d allocation=%+v", restored.startedProcesses, restored.rootProcess.allocated)
		}
		cut = entry.LSN
		break
	}
	if cut == 0 || observedChildren != 2 {
		t.Fatalf("observed %d retained descendants and final checkpoint %d", observedChildren, cut)
	}
	if err := runtime.Close(ctx); err != nil {
		t.Fatal(err)
	}
	replacement := kernelRuntime(t, Config{Store: store})
	recovered, err := replacement.Recover(ctx, program, handle.ID())
	if err != nil {
		t.Fatalf("reaped history required a retired program implementation: %v", err)
	}
	inspection := controlValue(replacement.Inspect(ctx, recovered.ID()))
	if len(inspection.Processes) != 1 {
		t.Fatal("recovery resurrected a reaped child")
	}
	if err := recovered.Answer(ctx, kernelWait().Key, 42); err != nil {
		t.Fatal(err)
	}
	if result := controlValue(recovered.Await(ctx)); controlValue(result.Output()) != 42 {
		t.Fatal("live state did not resume from the checkpoint")
	}
}

type contextValueKey struct{}

type contextDefinition struct{ descriptor Descriptor }

func (c contextDefinition) Descriptor() Descriptor         { return c.descriptor }
func (contextDefinition) Start(Payload) (Execution, error) { return contextExecution{}, nil }

func (contextDefinition) Restore(ctx context.Context, point RestorePoint) (Execution, error) {
	if ctx.Value(contextValueKey{}) != nil {
		return nil, errors.New("host context leaked into restoration")
	}
	if _, err := point.State.Decode[bool]("test.context"); err != nil {
		return nil, err
	}
	return contextExecution{}, nil
}

type contextExecution struct{}

func (contextExecution) Snapshot() (ExecutionState, error) {
	return NewExecutionState("test.context", true)
}

func (contextExecution) Step(ctx context.Context, turn Turn) (Transition, error) {
	if ctx.Value(contextValueKey{}) != nil {
		return Transition{}, errors.New("host context became an unrecorded Step input")
	}
	if turn.Messages.Len() == 0 {
		return Yield(0, nil, kernelWait())
	}
	return Complete(1, turn.Messages.At(0).(Signal).Payload())
}

func TestHostContextValuesCannotChangeLiveOrRecoveredSteps(t *testing.T) {
	for _, interval := range []uint64{1, defaultCheckpointInterval} {
		name := "log replay"
		if interval == 1 {
			name = "checkpoint restore"
		}
		t.Run(name, func(t *testing.T) {
			store := NewMemoryStore()
			runtime := kernelRuntime(t, Config{Store: store, CheckpointInterval: interval})
			program := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: contextDefinition{descriptor: kernelDescriptor(t, "test.context")}, Revision: "one"}))
			ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), contextValueKey{}, "first host"), kernelTestTimeout)
			defer cancel()
			handle := controlValue(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
			waitForKernelStep(t, ctx, handle, 1)
			if err := runtime.Close(ctx); err != nil {
				t.Fatal(err)
			}
			replacement := kernelRuntime(t, Config{Store: store})
			recovered := controlValue(replacement.Recover(context.WithValue(ctx, contextValueKey{}, "second host"), program, handle.ID()))
			if err := recovered.Answer(ctx, kernelWait().Key, 11); err != nil {
				t.Fatal(err)
			}
			if result := controlValue(recovered.Await(ctx)); controlValue(result.Output()) != 11 {
				t.Fatal("host metadata changed deterministic progress")
			}
		})
	}
}

type simultaneousStartStore struct {
	store   *MemoryStore
	arrived chan struct{}
	release <-chan struct{}
}

func (s *simultaneousStartStore) Load(ctx context.Context, root ProcessID) (Log, bool, error) {
	return s.store.Load(ctx, root)
}

func (s *simultaneousStartStore) Read(ctx context.Context, root ProcessID, after LSN) iter.Seq2[Entry, error] {
	return s.store.Read(ctx, root, after)
}

func (s *simultaneousStartStore) Append(ctx context.Context, batch Batch) error {
	if batch.After() == 0 {
		s.arrived <- struct{}{}
		select {
		case <-s.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return s.store.Append(ctx, batch)
}

func TestSeparateRuntimesResolveConcurrentStartAtTheLog(t *testing.T) {
	for _, conflicting := range []bool{false, true} {
		name := "same intent"
		if conflicting {
			name = "conflicting intent"
		}
		t.Run(name, func(t *testing.T) {
			release := make(chan struct{})
			store := &simultaneousStartStore{store: NewMemoryStore(), arrived: make(chan struct{}, 2), release: release}
			left, right := kernelRuntime(t, Config{Store: store}), kernelRuntime(t, Config{Store: store})
			program := treeFixtureProgram(t, left, 0, true, false, Budget{})
			id := hostStartID()
			ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
			defer cancel()
			type submission struct {
				handle *Handle[int]
				err    error
			}
			completed := make(chan submission, 2)
			for index, runtime := range []*Runtime{left, right} {
				input := 0
				if conflicting {
					input = index
				}
				go func() {
					handle, err := runtime.Start(ctx, program, StartRequest[int]{ID: id, Input: input})
					completed <- submission{handle, err}
				}()
			}
			for range 2 {
				select {
				case <-store.arrived:
				case <-ctx.Done():
					close(release)
					t.Fatal(ctx.Err())
				}
			}
			close(release)
			conflicts := 0
			for range 2 {
				response := <-completed
				if response.err != nil {
					if _, ok := errors.AsType[*StartConflictError](response.err); !conflicting || !ok {
						t.Fatal(response.err)
					}
					conflicts++
					continue
				}
				if response.handle.ID() != id.Root() || response.handle.Epoch() != 1 {
					t.Fatal("duplicate submission created another root or writer epoch")
				}
			}
			if conflicting && conflicts != 1 || !conflicting && conflicts != 0 {
				t.Fatalf("start conflicts=%d", conflicts)
			}
			log, _, err := store.Load(ctx, id.Root())
			if err != nil {
				t.Fatal(err)
			}
			starts := 0
			for _, entry := range log.Entries {
				if _, started := entry.Record.(Started); started {
					starts++
				}
			}
			if starts != 1 || log.Epoch() != 1 {
				t.Fatalf("storage admitted competing owners: starts=%d epoch=%d", starts, log.Epoch())
			}
		})
	}
}

func TestUsageWireKeepsExplicitZeroCounters(t *testing.T) {
	usage := Usage{}
	if err := usage.UnmarshalJSON([]byte(`{"committed_steps":0,"prepared_effects":0,"accepted_messages":0}`)); err != nil {
		t.Fatal(err)
	}
	if usage != (Usage{}) {
		t.Fatal("zero counters gained usage")
	}
	for _, invalid := range []string{`{}`, `{"committed_steps":0,"prepared_effects":0}`, `{"committed_steps":0,"prepared_effects":0,"accepted_messages":0,"settled":1}`} {
		if err := usage.UnmarshalJSON([]byte(invalid)); err == nil {
			t.Fatalf("incomplete or competing usage representation accepted: %s", invalid)
		}
	}
}

type publicationStore struct {
	store    *MemoryStore
	accepted chan struct{}
	release  <-chan struct{}
}

func (p publicationStore) Load(ctx context.Context, root ProcessID) (Log, bool, error) {
	return p.store.Load(ctx, root)
}

func (p publicationStore) Read(ctx context.Context, root ProcessID, after LSN) iter.Seq2[Entry, error] {
	return p.store.Read(ctx, root, after)
}

func (p publicationStore) Append(ctx context.Context, batch Batch) error {
	if err := p.store.Append(ctx, batch); err != nil {
		return err
	}
	if batch.After() == 0 {
		close(p.accepted)
		select {
		case <-p.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func TestCloseJoinsAnAcceptedStartBeforeLocalPublication(t *testing.T) {
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	store := publicationStore{store: NewMemoryStore(), accepted: make(chan struct{}), release: release}
	admitted := make(chan context.Context, 1)
	runtime := kernelRuntime(t, Config{Store: store, ProcessAdmitter: ProcessAdmitterFunc(func(ctx context.Context, _ ProcessAdmission) error {
		admitted <- ctx
		return nil
	})})
	program := treeFixtureProgram(t, runtime, 0, false, false, Budget{})
	id := hostStartID()
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	returned := make(chan error, 1)
	go func() {
		_, err := runtime.Start(ctx, program, StartRequest[int]{ID: id})
		returned <- err
	}()
	select {
	case <-store.accepted:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	closeContext, stopWaiting := context.WithCancel(ctx)
	stopWaiting()
	if err := runtime.Close(closeContext); !errors.Is(err, context.Canceled) {
		t.Fatalf("Close could not leave a bounded wait: %v", err)
	}
	admission := <-admitted
	select {
	case <-admission.Done():
	case <-ctx.Done():
		t.Fatal("Close did not cancel pending publication")
	}
	close(release)
	if err := <-returned; !errors.Is(err, ErrClosed) {
		t.Fatalf("a new local writer appeared after Close: %v", err)
	}
	if err := runtime.Close(ctx); err != nil {
		t.Fatal(err)
	}
	log, _, err := store.Load(ctx, id.Root())
	if err != nil || log.Head() != 2 || log.Epoch() != 1 {
		t.Fatalf("closing changed the accepted start: head=%d epoch=%d error=%v", log.Head(), log.Epoch(), err)
	}
	if _, found := runtime.Process(id.Root()); found {
		t.Fatal("closed Runtime retained an unpublished writer")
	}
	replacement := kernelRuntime(t, Config{Store: store.store})
	recovered := controlValue(replacement.Recover(ctx, program, id.Root()))
	if result := controlValue(recovered.Await(ctx)); controlValue(result.Output()) != 0 {
		t.Fatal("accepted start could not recover after local publication was canceled")
	}
}

func TestRecoveryActivationFailureDoesNotPublishAWriter(t *testing.T) {
	for _, acknowledged := range []bool{false, true} {
		name := "before append"
		if acknowledged {
			name = "lost acknowledgment"
		}
		t.Run(name, func(t *testing.T) {
			store := NewMemoryStore()
			original := kernelRuntime(t, Config{Store: store})
			program := lifecycleEchoProgram(t, original, "test.activation")
			handle := controlValue(original.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
			ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
			defer cancel()
			waitForKernelStep(t, ctx, handle, 1)
			if err := original.Close(ctx); err != nil {
				t.Fatal(err)
			}
			cause := errors.New("activation acknowledgment interrupted")
			fault := &lifecycleFaultStore{store: store, kind: RecordKindActivated, cause: cause, commitFirst: acknowledged}
			replacement := kernelRuntime(t, Config{Store: fault})
			if recovered, err := replacement.Recover(ctx, program, handle.ID()); !errors.Is(err, cause) || recovered != nil {
				t.Fatalf("unacknowledged activation published a handle: %v", err)
			}
			if _, found := replacement.Process(handle.ID()); found {
				t.Fatal("unacknowledged activation acquired local ownership")
			}
			log, _, err := store.Load(ctx, handle.ID())
			if err != nil {
				t.Fatal(err)
			}
			wantEpoch := Epoch(1)
			if acknowledged {
				wantEpoch++
			}
			if log.Epoch() != wantEpoch {
				t.Fatalf("activation failure changed the durable epoch: %d", log.Epoch())
			}
			recovered := controlValue(replacement.Recover(ctx, program, handle.ID()))
			if recovered.Epoch() != wantEpoch+1 {
				t.Fatal("retry reused an ambiguous writer epoch")
			}
			if err := recovered.Answer(ctx, kernelWait().Key, 9); err != nil {
				t.Fatal(err)
			}
			if result := controlValue(recovered.Await(ctx)); controlValue(result.Output()) != 9 {
				t.Fatal("retry could not resume the accepted computation")
			}
		})
	}
}

func TestOpaqueCheckpointRejectionCannotAdvanceTheEpoch(t *testing.T) {
	store := NewMemoryStore()
	original := kernelRuntime(t, Config{Store: store, CheckpointInterval: 1})
	program := lifecycleEchoProgram(t, original, "test.checkpoint_owner")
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
	log, err := original.History(ctx, handle.ID())
	if err != nil {
		t.Fatal(err)
	}
	records := make([]Record, len(log.Entries))
	for index, entry := range log.Entries {
		records[index] = entry.Record
		if checkpoint, ok := entry.Record.(Checkpoint); ok {
			checkpoint.Processes[0].State = controlValue(NewExecutionState("test.foreign_state", 0))
			records[index] = checkpoint
		}
	}
	corrupted := NewMemoryStore()
	if appendErr := corrupted.Append(ctx, controlValue(NewBatch(log.Root, 0, 0, records...))); appendErr != nil {
		t.Fatal(appendErr)
	}
	replacement := kernelRuntime(t, Config{Store: corrupted})
	if _, recoveryErr := replacement.Recover(ctx, program, log.Root); !errors.Is(recoveryErr, ErrInvalidExecutionState) {
		t.Fatalf("checkpoint bypassed its opaque-state owner: %v", recoveryErr)
	}
	retained, _, err := corrupted.Load(ctx, log.Root)
	if err != nil || retained.Head() != log.Head() || retained.Epoch() != log.Epoch() {
		t.Fatal("failed restoration acquired a writer or changed history")
	}
}

// resumeDefinition reports how recovery created its Execution.
type resumeDefinition struct {
	descriptor Descriptor
	origins    chan string
}

func (r *resumeDefinition) Descriptor() Descriptor { return r.descriptor }

func (r *resumeDefinition) Start(input Payload) (Execution, error) {
	r.origins <- "start " + string(input.JSON())
	return r.execution(input), nil
}

func (r *resumeDefinition) Restore(_ context.Context, point RestorePoint) (Execution, error) {
	r.origins <- "restore " + string(point.Input.JSON())
	return r.execution(point.Input), nil
}

func (*resumeDefinition) execution(input Payload) Execution {
	return &boundaryExecution{step: func(context.Context, Turn) (Transition, error) { return Complete(0, input) }}
}

func TestRecoveryStartsAProcessThatNeverSteppedAndRestoresOneThatDid(t *testing.T) {
	for _, test := range []struct {
		name     string
		progress ProcessProgress
		state    ExecutionState
		want     string
	}{
		{name: "unstarted", want: "start 42"},
		{name: "stepped", progress: ProcessProgress{CommittedSteps: 1}, state: controlValue(NewExecutionState("test.boundary", 0)), want: "restore 42"},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := NewMemoryStore()
			runtime := kernelRuntime(t, Config{Store: store})
			definition := &resumeDefinition{descriptor: kernelDescriptor(t, "test.resume"), origins: make(chan string, 4)}
			program := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: definition, Revision: "one"}))
			started := Started{Process: hostStartID().Root(), Program: program.ProgramRef(), Input: controlValue(EncodePayload(42)), Limits: DefaultTreeLimits(), At: recordedNow()}
			records := []Record{started, Activated{}}
			if test.progress.CommittedSteps != 0 {
				records = append(records, Stepped{Process: started.Process, Step: 1, Transition: controlValue(Continue(0)), At: started.At})
			}
			records = append(records, Checkpoint{Processes: []ProcessCheckpoint{{Started: started, Progress: test.progress, State: test.state}}})
			if err := store.Append(t.Context(), controlValue(NewBatch(started.Process, 0, 0, records...))); err != nil {
				t.Fatal(err)
			}
			handle := controlValue(runtime.Recover(t.Context(), program, started.Process))
			if output := controlValue(controlValue(handle.Await(t.Context())).Output()); output != 42 {
				t.Fatalf("recovered output = %d", output)
			}
			if got := <-definition.origins; got != test.want || len(definition.origins) != 0 {
				t.Fatalf("recovery used %q, want only %q", got, test.want)
			}
		})
	}
}
