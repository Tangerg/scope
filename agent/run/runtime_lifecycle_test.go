package run

import (
	"context"
	"errors"
	"iter"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func lifecycleEchoProgram(t testing.TB, runtime *Runtime, name string) Program[int, int] {
	t.Helper()
	definition := &boundaryDefinition{descriptor: kernelDescriptor(t, name), step: func(_ context.Context, turn Turn) (Transition, error) {
		if turn.Messages.Len() == 0 {
			return Yield(0, nil, kernelWait())
		}
		signal, ok := turn.Messages.At(0).(Signal)
		if !ok {
			return Transition{}, ErrInvalidMessage
		}
		return Complete(1, signal.Payload())
	}}
	return controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: definition, Revision: "one"}))
}

func lifecycleCallDefinition(t testing.TB, policy EffectPolicy) *boundaryDefinition {
	t.Helper()
	effect := controlValue(NewDispatcherEffect(controlValue(ParsePayload([]byte(`0`))), policy))
	return &boundaryDefinition{descriptor: kernelDescriptor(t, "test.lifecycle.call"), step: func(_ context.Context, turn Turn) (Transition, error) {
		if turn.Step == 1 {
			return Yield(0, []Effect{effect})
		}
		return Complete(uint32(turn.Messages.Len()), controlValue(EncodePayload(7)))
	}}
}

func lifecycleCallProgram(t testing.TB, runtime *Runtime, policy EffectPolicy, dispatcher Dispatcher) Program[int, int] {
	t.Helper()
	return controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: lifecycleCallDefinition(t, policy), Dispatcher: dispatcher, Revision: "one"}))
}

func lifecycleUnknown(t *testing.T, ctx context.Context, handle *Handle[int]) EffectID {
	t.Helper()
	for entry, err := range handle.Observe(ctx, 0) {
		if err != nil {
			t.Fatal(err)
		}
		if settled, ok := entry.Record.(EffectSettled); ok && settled.Outcome.Status() == SettlementStatusUnknown {
			return settled.ID
		}
	}
	t.Fatal("effect never acquired an unknown outcome")
	return EffectID{}
}

func TestKillExitsWithItsUncertaintyRetained(t *testing.T) {
	store := NewMemoryStore()
	runtime := kernelRuntime(t, Config{Store: store})
	var calls atomic.Int32
	dispatcher := DispatcherFunc(func(context.Context, EffectRequest, DeltaEmitter) (Settlement, error) {
		calls.Add(1)
		return NewSettlement(SettlementStatusUnknown, controlValue(ParsePayload([]byte(`null`))))
	})
	program := lifecycleCallProgram(t, runtime, replaySameIdentity, dispatcher)
	handle := controlValue(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	effect := lifecycleUnknown(t, ctx, handle)
	if err := handle.Kill(ctx, "kill requested"); err != nil {
		t.Fatal(err)
	}
	result := controlValue(handle.Await(ctx))
	if result.Termination().Status() != StatusKilled || result.Termination().Reason() != "kill requested" || calls.Load() != 1 {
		t.Fatalf("kill waited on or replaced its uncertain work: %+v calls=%d", result.Termination(), calls.Load())
	}
	process, found := controlValue(handle.Inspect(ctx)).Process(handle.ID())
	if !found || process.Status != StatusKilled || len(process.PendingEffects) != 1 || process.PendingEffects[0].Request.ID() != effect || process.PendingEffects[0].Outcome.Status() != SettlementStatusUnknown {
		t.Fatalf("exit discarded the unknown outcome: %+v", process)
	}
	log, _, err := store.Load(ctx, handle.ID())
	if err != nil {
		t.Fatal(err)
	}
	var unknownAt, exitedAt LSN
	for _, entry := range log.Entries {
		switch record := entry.Record.(type) {
		case EffectSettled:
			if record.Outcome.Status() != SettlementStatusUnknown {
				t.Fatalf("kill invented a definite outcome: %+v", record)
			}
			unknownAt = entry.LSN
		case Exited:
			exitedAt = entry.LSN
		}
	}
	if unknownAt == 0 || exitedAt <= unknownAt {
		t.Fatalf("unknown=%d exited=%d, want the Unknown recorded before the Exit", unknownAt, exitedAt)
	}
	// The Exit closes the process history: no later record can settle the
	// Effect the exited process still reports as Unknown.
	late := log
	late.Entries = append(slices.Clone(log.Entries), Entry{LSN: log.Head() + 1, Epoch: log.Entries[len(log.Entries)-1].Epoch, Record: EffectSettled{ID: effect, Outcome: controlValue(NewSettlement(SettlementStatusSucceeded, controlValue(ParsePayload([]byte(`7`))))), At: recordedNow()}})
	if err := late.Validate(); !errors.Is(err, ErrInvalidLog) {
		t.Fatalf("a settlement after Exit was admitted: %v", err)
	}
	checkpoint := controlValue(controlValue(log.fold(nil)).checkpoint())
	segment := Log{Root: log.Root, Entries: []Entry{{LSN: log.Head() + 1, Epoch: log.Entries[len(log.Entries)-1].Epoch, Record: checkpoint}}}
	restored, found := controlValue(segment.Inspect()).Process(handle.ID())
	if !found || restored.Status != StatusKilled || len(restored.PendingEffects) != 1 || restored.PendingEffects[0].Outcome.Status() != SettlementStatusUnknown {
		t.Fatalf("checkpoint lost the exited process's Unknown Effect: %+v", restored)
	}
	for _, view := range []ProcessInspection{process, restored} {
		outcome := view.PendingEffects[0].Outcome
		if _, interrupted := outcome.Interruption(); interrupted || !outcome.Payload().Equal(nullPayload) {
			t.Fatal("kill replaced explicit null evidence with an interruption")
		}
	}
	replacement := kernelRuntime(t, Config{Store: store})
	recovered := controlValue(replacement.Recover(ctx, lifecycleCallProgram(t, replacement, replaySameIdentity, dispatcher), handle.ID()))
	if result := controlValue(recovered.Await(ctx)); result.Termination().Status() != StatusKilled || calls.Load() != 1 {
		t.Fatalf("recovery replayed killed work or changed its Exit: %+v calls=%d", result.Termination(), calls.Load())
	}
}

func TestForegroundContextControlsTheTreeButStartDetaches(t *testing.T) {
	for _, deadline := range []bool{false, true} {
		name := "canceled"
		wantErr, wantCause := error(context.Canceled), TerminationCauseHostCancellation
		if deadline {
			name, wantErr, wantCause = "deadline", context.DeadlineExceeded, TerminationCauseHostDeadline
		}
		t.Run(name, func(t *testing.T) {
			started := make(chan ProcessID, 1)
			runtime := kernelRuntime(t, Config{})
			definition := &boundaryDefinition{descriptor: kernelDescriptor(t, "test.foreground"), step: func(_ context.Context, turn Turn) (Transition, error) {
				if turn.Step == 1 {
					started <- turn.Process
				}
				return Yield(uint32(turn.Messages.Len()), nil, kernelWait())
			}}
			program := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: definition, Revision: "one"}))
			ctx, cancel := context.WithCancel(t.Context())
			if deadline {
				cancel()
				ctx, cancel = context.WithTimeout(t.Context(), 300*time.Millisecond)
			}
			defer cancel()
			returned := make(chan error, 1)
			go func() {
				_, err := runtime.Run(ctx, program, 0)
				returned <- err
			}()
			observation, observationCancel := context.WithTimeout(t.Context(), kernelTestTimeout)
			defer observationCancel()
			var root ProcessID
			select {
			case root = <-started:
			case <-observation.Done():
				t.Fatal(observation.Err())
			}
			observer := &Handle[int]{runtime: runtime, id: root, program: program.ProgramRef(), epoch: 1}
			waitForKernelStep(t, observation, observer, 1)
			if !deadline {
				cancel()
			}
			select {
			case err := <-returned:
				var interrupted *RuntimeError
				if !errors.Is(err, wantErr) || !errors.As(err, &interrupted) || interrupted.ProcessID() != root || interrupted.Epoch() != 1 || interrupted.After() == 0 {
					t.Fatalf("foreground context outcome lost its recovery identity: %v", err)
				}
			case <-observation.Done():
				t.Fatal("foreground execution ignored caller cancellation")
			}
			if _, present := runtime.Process(root); present {
				t.Fatal("Run retained its anonymous local writer")
			}
			recovered := controlValue(runtime.Recover(observation, program, root))
			result := controlValue(recovered.Await(observation))
			if result.Termination().Cause() != wantCause {
				t.Fatalf("foreground context cause=%s", result.Termination().Cause())
			}
		})
		t.Run("detached "+name, func(t *testing.T) {
			runtime := kernelRuntime(t, Config{})
			program := lifecycleEchoProgram(t, runtime, "test.detached")
			ctx, cancel := context.WithCancel(t.Context())
			if deadline {
				cancel()
				ctx, cancel = context.WithTimeout(t.Context(), 100*time.Millisecond)
			}
			defer cancel()
			handle := controlValue(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
			observation, observationCancel := context.WithTimeout(t.Context(), kernelTestTimeout)
			defer observationCancel()
			waitForKernelStep(t, observation, handle, 1)
			if !deadline {
				cancel()
			}
			<-ctx.Done()
			if err := handle.Answer(observation, kernelWait().Key, 42); err != nil {
				t.Fatal(err)
			}
			result := controlValue(handle.Await(observation))
			if output, err := result.Output(); err != nil || output != 42 {
				t.Fatalf("Start retained caller cancellation: output=%d error=%v", output, err)
			}
		})
	}
}

func TestReleaseTreeDropsOnlyStoppedLocalOwnership(t *testing.T) {
	store := NewMemoryStore()
	runtime := kernelRuntime(t, Config{Store: store})
	program := lifecycleEchoProgram(t, runtime, "test.release")
	request := StartRequest[int]{ID: hostStartID()}
	handle := controlValue(runtime.Start(t.Context(), program, request))
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	waitForKernelStep(t, ctx, handle, 1)
	if err := runtime.ReleaseTree(ctx, handle.ID()); !errors.Is(err, ErrActiveProcesses) {
		t.Fatalf("released an active tree: %v", err)
	}
	if _, err := runtime.Recover(ctx, program, handle.ID()); !errors.Is(err, ErrActiveProcesses) {
		t.Fatalf("recovered over an active local writer: %v", err)
	}
	if err := runtime.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err := runtime.ReleaseTree(ctx, handle.ID()); err != nil {
		t.Fatal(err)
	}
	if _, present := runtime.Process(handle.ID()); present {
		t.Fatal("released tree retains a process authority")
	}
	if err := runtime.ReleaseTree(ctx, handle.ID()); !errors.Is(err, ErrTreeNotFound) {
		t.Fatalf("duplicate release=%v", err)
	}
	if _, err := runtime.Start(ctx, program, request); !errors.Is(err, ErrClosed) {
		t.Fatalf("released closed runtime restarted work: %v", err)
	}
	if _, err := runtime.Inspect(ctx, handle.ID()); err != nil {
		t.Fatalf("release erased durable observations: %v", err)
	}
	replacement := kernelRuntime(t, Config{Store: store})
	replacementProgram := lifecycleEchoProgram(t, replacement, "test.release")
	recovered := controlValue(replacement.Recover(ctx, replacementProgram, handle.ID()))
	if err := recovered.Answer(ctx, kernelWait().Key, 42); err != nil {
		t.Fatal(err)
	}
	result := controlValue(recovered.Await(ctx))
	if output, err := result.Output(); err != nil || output != 42 {
		t.Fatalf("released work did not recover: %d %v", output, err)
	}
	if err := replacement.ReleaseTree(ctx, handle.ID()); err != nil {
		t.Fatal(err)
	}
	observer := controlValue(replacement.Start(ctx, replacementProgram, request))
	if observer.tree != nil || observer.Epoch() != recovered.Epoch() {
		t.Fatal("retry recreated local ownership after release")
	}
	if output, err := controlValue(observer.Await(ctx)).Output(); err != nil || output != 42 {
		t.Fatalf("released result disappeared: %d %v", output, err)
	}
}

func TestStartReconnectionRequiresAnExistingMatchingIntent(t *testing.T) {
	ctx := t.Context()
	var admissions atomic.Int32
	runtime := kernelRuntime(t, Config{ProcessAdmitter: ProcessAdmitterFunc(func(context.Context, ProcessAdmission) error {
		admissions.Add(1)
		return nil
	})})
	program := lifecycleEchoProgram(t, runtime, "test.reconnect")
	req := StartRequest[int]{ID: hostStartID(), Input: 7, RequireExisting: true}
	if handle, err := runtime.Start(ctx, program, req); handle != nil || !errors.Is(err, ErrTreeNotFound) || admissions.Load() != 0 {
		t.Fatalf("missing log: handle=%v err=%v admissions=%d", handle, err, admissions.Load())
	}
	start := req
	start.RequireExisting = false
	original := controlValue(runtime.Start(ctx, program, start))
	attached := controlValue(runtime.Start(ctx, program, req))
	if attached.ID() != original.ID() || attached.Epoch() != original.Epoch() || admissions.Load() != 1 {
		t.Fatalf("reconnected to %v at epoch %d with %d admissions", attached.ID(), attached.Epoch(), admissions.Load())
	}
	req.Input++
	failed, err := runtime.Start(ctx, program, req)
	if conflict, ok := errors.AsType[*StartConflictError](err); !ok || failed != nil || conflict.Root != original.ID() {
		t.Fatalf("conflicting intent: handle=%v err=%v", failed, err)
	}
	if err = original.Cancel(ctx, Cancellation{Target: original.ID(), Reason: "done"}); err != nil {
		t.Fatal(err)
	}
	if _, err = original.Await(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentDuplicateStartSharesOneAdmissionAndEpoch(t *testing.T) {
	store := NewMemoryStore()
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	var admissions atomic.Int32
	runtime := kernelRuntime(t, Config{Store: store, ProcessAdmitter: ProcessAdmitterFunc(func(ctx context.Context, _ ProcessAdmission) error {
		if admissions.Add(1) == 1 {
			close(entered)
		}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})})
	program := lifecycleEchoProgram(t, runtime, "test.concurrent_start")
	request := StartRequest[int]{ID: hostStartID(), Input: 7}
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	type startResult struct {
		handle *Handle[int]
		err    error
	}
	const callers = 8
	results := make(chan startResult, callers)
	start := func() {
		handle, err := runtime.Start(ctx, program, request)
		results <- startResult{handle, err}
	}
	go start()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for index := 1; index < callers; index++ {
		go start()
	}
	canceled, cancelDuplicate := context.WithCancel(ctx)
	failed := make(chan error, 1)
	go func() {
		_, err := runtime.Start(canceled, program, request)
		failed <- err
	}()
	cancelDuplicate()
	if err := <-failed; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled duplicate affected the active claim: %v", err)
	}
	releaseOnce.Do(func() { close(release) })
	var first *Handle[int]
	for range callers {
		select {
		case result := <-results:
			if result.err != nil {
				t.Fatal(result.err)
			}
			if first == nil {
				first = result.handle
			}
			if result.handle.ID() != first.ID() || result.handle.Epoch() != first.Epoch() || result.handle.tree != first.tree {
				t.Fatal("duplicate start acquired another execution authority")
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	log, _, err := store.Load(ctx, first.ID())
	if err != nil {
		t.Fatal(err)
	}
	starts, activations := 0, 0
	for _, entry := range log.Entries {
		switch entry.Record.(type) {
		case Started:
			starts++
		case Activated:
			activations++
		}
	}
	if admissions.Load() != 1 || starts != 1 || activations != 1 {
		t.Fatalf("duplicate durable facts: admissions=%d starts=%d epochs=%d", admissions.Load(), starts, activations)
	}
	if err := first.Cancel(ctx, Cancellation{Target: first.ID(), Reason: "test finished"}); err != nil {
		t.Fatal(err)
	}
	if _, err := first.Await(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestTerminalSignalRetriesUseTheCommittedReceipt(t *testing.T) {
	runtime := kernelRuntime(t, Config{})
	program := lifecycleEchoProgram(t, runtime, "test.terminal_receipt")
	request := StartRequest[int]{ID: hostStartID()}
	handle := controlValue(runtime.Start(t.Context(), program, request))
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	waitForKernelStep(t, ctx, handle, 1)
	if err := handle.Answer(ctx, kernelWait().Key, 42); err != nil {
		t.Fatal(err)
	}
	controlValue(handle.Await(ctx))
	<-handle.tree.done
	signal := controlValue(answerSignal(kernelWait().Key, controlValue(EncodePayload(42))))
	if accepted, err := handle.DeliverSignals(ctx, signal); err != nil || accepted {
		t.Fatalf("acknowledged signal could not be retried after Exit: accepted=%t error=%v", accepted, err)
	}
	if err := handle.Answer(ctx, kernelWait().Key, 43); !errors.Is(err, ErrSignalConflict) {
		t.Fatalf("changed terminal answer was accepted: %v", err)
	}
	before := controlValue(handle.Inspect(ctx)).Head
	fresh := controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("new-after-exit")), Payload: controlValue(EncodePayload(1))}))
	if accepted, err := handle.DeliverSignals(ctx, signal, fresh); err == nil || accepted {
		t.Fatalf("partial terminal batch admitted a new signal: accepted=%t error=%v", accepted, err)
	}
	if after := controlValue(handle.Inspect(ctx)).Head; after != before {
		t.Fatal("terminal retry advanced the durable log")
	}
	if err := runtime.ReleaseTree(ctx, handle.ID()); err != nil {
		t.Fatal(err)
	}
	observer := controlValue(runtime.Start(ctx, program, request))
	if err := observer.Answer(ctx, kernelWait().Key, 42); err != nil {
		t.Fatalf("receipt disappeared with local actor: %v", err)
	}
}

func TestReapedChildAnswerRetryUsesHistoricalReceipt(t *testing.T) {
	store := &readSpanStore{Store: NewMemoryStore()}
	runtime := kernelRuntime(t, Config{Store: store})
	child := lifecycleEchoProgram(t, runtime, "test.child_receipt")
	parent := &treeFixtureDefinition{descriptor: kernelDescriptor(t, "test.parent_receipt"), children: []Program[Payload, Payload]{child.Erase()}, hold: true}
	program := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: parent, Children: parent.children, Revision: "one"}))
	handle := controlValue(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	childID := controlValue(handle.ID().Child(controlValue(ParseChildKey("child-0"))))
	var childStarted, childAnswered, childExited LSN
	for entry, err := range handle.Observe(ctx, 0) {
		if err != nil {
			t.Fatal(err)
		}
		if started, ok := entry.Record.(Spawned); ok && started.Process == childID {
			childStarted = entry.LSN
		}
		if stepped, ok := entry.Record.(Stepped); ok && stepped.Process == childID {
			break
		}
	}
	childHandle, found := runtime.Process(childID)
	if !found {
		t.Fatal("admitted child not locally available")
	}
	if err := childHandle.Answer(ctx, kernelWait().Key, 42); err != nil {
		t.Fatal(err)
	}
	for {
		committed := handle.tree.nextCommit()
		if _, retained := runtime.Process(childID); !retained {
			break
		}
		select {
		case <-committed:
		case <-ctx.Done():
			t.Fatal("drained child still owns active process state", ctx.Err())
		}
	}
	history := controlValue(runtime.History(ctx, handle.ID()))
	for _, entry := range history.Entries {
		if answer, ok := entry.Record.(SignalAdmitted); ok && answer.Process == childID {
			childAnswered = entry.LSN
		}
		if exited, ok := entry.Record.(Exited); ok && exited.Process == childID {
			childExited = entry.LSN
		}
	}
	store.span.Store(nil)
	if err := childHandle.Answer(ctx, kernelWait().Key, 42); err != nil {
		t.Fatalf("reaped child lost acknowledged answer receipt: %v", err)
	}
	if span := store.span.Load(); span == nil || span.after != childStarted-1 || span.last != childExited {
		t.Fatalf("receipt lookup read %+v, want the child's lifetime (%d, %d]", span, childStarted-1, childExited)
	}
	absent := controlValue(handle.ID().Child(controlValue(ParseChildKey("never-started"))))
	if _, err := runtime.Answered(ctx, absent, kernelWait().Key, controlValue(EncodePayload(42))); !errors.Is(err, ErrProcessNotFound) {
		t.Fatalf("unstarted child answered with %v", err)
	}
	if err := childHandle.Answer(ctx, kernelWait().Key, 43); !errors.Is(err, ErrSignalConflict) {
		t.Fatalf("changed answer after reaping=%v", err)
	}
	missing := controlValue(childID.Child(controlValue(ParseChildKey("never-started"))))
	if _, err := runtime.Answered(ctx, missing, kernelWait().Key, controlValue(EncodePayload(42))); !errors.Is(err, ErrProcessNotFound) {
		t.Fatalf("unstarted descendant answered with %v", err)
	}
	if err := handle.Cancel(ctx, Cancellation{Target: handle.ID(), Reason: "test finished"}); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Await(ctx); err != nil {
		t.Fatal(err)
	}
	lifetime := history.Entries[childStarted-1 : childExited]
	admitted := history.Entries[childAnswered-1].Record.(SignalAdmitted)
	changed := admitted
	changed.Signal = controlValue(NewSignal(SignalConfig{ID: changed.Signal.ID(), Wait: changed.Signal.Wait(), Payload: controlValue(EncodePayload(43))}))
	second := changed
	second.Signal = controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("another-answer")), Wait: second.Signal.Wait(), Payload: second.Signal.Payload()}))
	replace := func(lsn LSN, record Record) []Entry {
		entries := slices.Clone(lifetime)
		entries[lsn-childStarted].Record = record
		return entries
	}
	for _, test := range []struct {
		name    string
		entries []Entry
		answer  Payload
	}{
		{"missing start", replace(childStarted, admitted), admitted.Signal.Payload()},
		{"truncated before exit", lifetime[:len(lifetime)-1], admitted.Signal.Payload()},
		{"repeated start", replace(childAnswered+1, lifetime[0].Record), admitted.Signal.Payload()},
		{"repeated receipt", replace(childAnswered+1, admitted), admitted.Signal.Payload()},
		{"changed signal", replace(childAnswered+1, changed), changed.Signal.Payload()},
		{"second answer", replace(childAnswered+1, second), second.Signal.Payload()},
	} {
		t.Run(test.name, func(t *testing.T) {
			// Load still proves the child was reaped. Only the historical read is corrupt.
			source := &integrityStore{log: Log{Root: history.Root, Entries: test.entries}}
			reader := kernelRuntime(t, Config{Store: &publicObservationStore{store: store, read: source.Read}})
			if answered, err := reader.Answered(t.Context(), childID, admitted.Signal.Wait(), test.answer); answered || !errors.Is(err, ErrInvalidLog) {
				t.Fatalf("corrupt lifetime confirmed answer=%v, error=%v", answered, err)
			}
		})
	}
}

// readSpanStore records the LSN range of the latest history read, so a test
// can prove a lookup stopped where its facts end instead of at the head.
type readSpanStore struct {
	Store
	span atomic.Pointer[readSpan]
}

type readSpan struct{ after, last LSN }

func (r *readSpanStore) Read(ctx context.Context, root ProcessID, after LSN) iter.Seq2[Entry, error] {
	return func(yield func(Entry, error) bool) {
		span := &readSpan{after: after, last: after}
		r.span.Store(span)
		for entry, err := range r.Store.Read(ctx, root, after) {
			if err == nil {
				span.last = entry.LSN
			}
			if !yield(entry, err) {
				return
			}
		}
	}
}

type lifecycleFaultStore struct {
	store       Store
	kind        RecordKind
	cause       error
	commitFirst bool
	failed      atomic.Bool
}

func (l *lifecycleFaultStore) Load(ctx context.Context, root ProcessID) (Log, bool, error) {
	return l.store.Load(ctx, root)
}

func (l *lifecycleFaultStore) Read(ctx context.Context, root ProcessID, after LSN) iter.Seq2[Entry, error] {
	return l.store.Read(ctx, root, after)
}

func (l *lifecycleFaultStore) Append(ctx context.Context, batch Batch) error {
	if !batch.HasRecord(l.kind) || !l.failed.CompareAndSwap(false, true) {
		return l.store.Append(ctx, batch)
	}
	if l.commitFirst {
		if err := l.store.Append(ctx, batch); err != nil {
			return err
		}
	}
	return l.cause
}

func TestRuntimeErrorPreservesStoreCauseAndAcknowledgedCoordinates(t *testing.T) {
	for _, commitFirst := range []bool{false, true} {
		name := "before commit"
		if commitFirst {
			name = "lost acknowledgment"
		}
		t.Run(name, func(t *testing.T) {
			store := NewMemoryStore()
			cause := errors.New("storage transport interrupted")
			fault := &lifecycleFaultStore{store: store, kind: RecordKindEffectSettled, cause: cause, commitFirst: commitFirst}
			runtime := kernelRuntime(t, Config{Store: fault})
			var calls atomic.Int32
			dispatcher := DispatcherFunc(func(context.Context, EffectRequest, DeltaEmitter) (Settlement, error) {
				calls.Add(1)
				return NewSettlement(SettlementStatusSucceeded, controlValue(ParsePayload([]byte(`7`))))
			})
			program := lifecycleCallProgram(t, runtime, replayNever, dispatcher)
			handle := controlValue(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
			ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
			defer cancel()
			_, err := handle.Await(ctx)
			var runtimeErr *RuntimeError
			if !errors.Is(err, cause) || !errors.As(err, &runtimeErr) {
				t.Fatalf("runtime lost underlying storage failure: %v", err)
			}
			pending := runtimeErr.PendingEffectIDs()
			if runtimeErr.ProcessID() != handle.ID() || runtimeErr.Epoch() != handle.Epoch() || len(pending) != 1 || pending[0].Process != handle.ID() || !strings.Contains(runtimeErr.Error(), handle.ID().String()) {
				t.Fatalf("runtime failure has misleading coordinates: %+v", runtimeErr)
			}
			pending[0] = EffectID{}
			if !runtimeErr.PendingEffectIDs()[0].Valid() {
				t.Fatal("caller mutation changed unresolved diagnostic identities")
			}
			log, _, loadErr := store.Load(ctx, handle.ID())
			if loadErr != nil {
				t.Fatal(loadErr)
			}
			wantHead := runtimeErr.After()
			if commitFirst {
				wantHead++
			}
			if log.Head() != wantHead {
				t.Fatalf("acknowledged head=%d durable head=%d", runtimeErr.After(), log.Head())
			}
			replacement := kernelRuntime(t, Config{Store: store})
			recovered := controlValue(replacement.Recover(ctx, lifecycleCallProgram(t, replacement, replayNever, dispatcher), handle.ID()))
			if !commitFirst {
				id := lifecycleUnknown(t, ctx, recovered)
				if err := recovered.ResolveUnknownEffect(ctx, id, controlValue(NewSettlement(SettlementStatusSucceeded, controlValue(ParsePayload([]byte(`7`)))))); err != nil {
					t.Fatal(err)
				}
			}
			result := controlValue(recovered.Await(ctx))
			if output, outputErr := result.Output(); outputErr != nil || output != 7 || calls.Load() != 1 {
				t.Fatalf("storage recovery repeated external work: output=%d calls=%d err=%v", output, calls.Load(), outputErr)
			}
		})
	}
}

func TestFailedSignalAdmissionPreservesItsStoreCauseOnRetry(t *testing.T) {
	store := NewMemoryStore()
	cause := errors.New("signal receipt was not committed")
	fault := &lifecycleFaultStore{store: store, kind: RecordKindSignalAdmitted, cause: cause}
	runtime := kernelRuntime(t, Config{Store: fault})
	program := lifecycleEchoProgram(t, runtime, "test.failed_signal")
	handle := controlValue(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	waitForKernelStep(t, ctx, handle, 1)
	before := controlValue(handle.Inspect(ctx)).Head
	if err := handle.Answer(ctx, kernelWait().Key, 42); !errors.Is(err, cause) {
		t.Fatalf("failed acknowledgment lost its storage cause: %v", err)
	}
	select {
	case <-handle.tree.done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var runtimeErr *RuntimeError
	if err := handle.Answer(ctx, kernelWait().Key, 42); !errors.Is(err, cause) || !errors.Is(err, ErrProcessNotActive) || !errors.As(err, &runtimeErr) {
		t.Fatalf("stopped writer retry hid its admission failure: %v", err)
	}
	if after := controlValue(handle.Inspect(ctx)).Head; after != before || runtimeErr.After() != before {
		t.Fatalf("failed admission advanced durable history: before=%d after=%d diagnostic=%d", before, after, runtimeErr.After())
	}
	replacement := kernelRuntime(t, Config{Store: store})
	recovered := controlValue(replacement.Recover(ctx, lifecycleEchoProgram(t, replacement, "test.failed_signal"), handle.ID()))
	if err := recovered.Answer(ctx, kernelWait().Key, 42); err != nil {
		t.Fatal(err)
	}
	result := controlValue(recovered.Await(ctx))
	if output, err := result.Output(); err != nil || output != 42 || result.Usage().AcceptedMessages != 1 {
		t.Fatalf("recovery treated a failed admission as committed: output=%d usage=%+v error=%v", output, result.Usage(), err)
	}
}

func TestRejectedSignalDoesNotClaimAcceptanceWhileTheWriterDrains(t *testing.T) {
	cause := errors.New("signal append rejected")
	store := &lifecycleFaultStore{store: NewMemoryStore(), kind: RecordKindSignalAdmitted, cause: cause}
	runtime := kernelRuntime(t, Config{Store: store})
	entered, release := make(chan struct{}), make(chan struct{})
	var released sync.Once
	defer released.Do(func() { close(release) })
	dispatcher := DispatcherFunc(func(context.Context, EffectRequest, DeltaEmitter) (Settlement, error) {
		close(entered)
		<-release
		return NewSettlement(SettlementStatusSucceeded, controlValue(ParsePayload([]byte(`0`))))
	})
	effect := controlValue(NewDispatcherEffect(controlValue(ParsePayload([]byte(`0`))), replayNever))
	definition := &boundaryDefinition{descriptor: kernelDescriptor(t, "test.admission_failure"), step: func(context.Context, Turn) (Transition, error) {
		return Yield(0, []Effect{effect}, kernelWait())
	}}
	program := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: definition, Dispatcher: dispatcher, Revision: "one"}))
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	handle := controlValue(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	signal := controlValue(answerSignal(kernelWait().Key, controlValue(EncodePayload(42))))
	if accepted, err := handle.DeliverSignals(ctx, signal); accepted || !errors.Is(err, cause) {
		t.Errorf("uncommitted signal claimed acceptance while draining: accepted=%t error=%v", accepted, err)
	}
	released.Do(func() { close(release) })
	if _, err := handle.Await(ctx); !errors.Is(err, cause) {
		t.Fatalf("drained writer lost the storage failure: %v", err)
	}
}

type childControlDefinition struct {
	descriptor Descriptor
	child      Program[int, int]
	control    func(ProcessID) (Effect, error)
}

func (c *childControlDefinition) Descriptor() Descriptor { return c.descriptor }

func (c *childControlDefinition) Start(Payload) (Execution, error) {
	return &childControlExecution{definition: c}, nil
}

func (c *childControlDefinition) Restore(ctx context.Context, point RestorePoint) (Execution, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	phase, err := point.State.Decode[childControlPhase]("test.child_control")
	if err != nil {
		return nil, err
	}
	return &childControlExecution{definition: c, phase: phase}, nil
}

type childControlExecution struct {
	definition *childControlDefinition
	phase      childControlPhase
}

type childControlPhase uint8

const (
	childControlPrepareStart childControlPhase = iota
	childControlAwaitStart
	childControlAwaitExit
)

func (c *childControlExecution) Snapshot() (ExecutionState, error) {
	return NewExecutionState("test.child_control", c.phase)
}

func (c *childControlExecution) Step(_ context.Context, turn Turn) (Transition, error) {
	consumed := uint32(turn.Messages.Len())
	switch c.phase {
	case childControlPrepareStart:
		c.phase = childControlAwaitStart
		childStart := controlValue(NewChildStartEffect(ChildSpec{Key: controlValue(ParseChildKey("controlled")), ProgramRef: c.definition.child.ProgramRef(), Input: controlValue(EncodePayload(0))}))
		return Yield(0, []Effect{childStart})
	case childControlAwaitStart:
		if turn.Messages.Len() != 1 {
			return Transition{}, ErrInvalidMessage
		}
		completion, ok := turn.Messages.At(0).(Completion)
		if !ok || completion.Outcome.Status() != SettlementStatusSucceeded {
			return Transition{}, ErrInvalidMessage
		}
		process, err := controlValue(ParsePayload(completion.Outcome.Payload().JSON())).Decode[ProcessID]()
		if err != nil {
			return Transition{}, err
		}
		effect, err := c.definition.control(process)
		if err != nil {
			return Transition{}, err
		}
		c.phase = childControlAwaitExit
		return Yield(consumed, []Effect{effect})
	default:
		for _, message := range turn.Messages.All {
			if _, ok := message.(Exit); ok {
				return Complete(consumed, controlValue(EncodePayload(1)))
			}
		}
		return Yield(consumed, nil)
	}
}

func TestFrameworkSendAndCancelAcknowledgeTheirDurableChildChange(t *testing.T) {
	signal := controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("child-input")), Payload: controlValue(EncodePayload(42))}))
	for _, test := range []struct {
		name    string
		control func(ProcessID) (Effect, error)
		status  Status
	}{
		{"send", func(id ProcessID) (Effect, error) { return NewChildSignalEffect(id, signal) }, StatusCompleted},
		{"cancel", func(id ProcessID) (Effect, error) { return NewChildCancelEffect(id, "parent no longer needs child") }, StatusCanceled},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := NewMemoryStore()
			runtime := kernelRuntime(t, Config{Store: store})
			definition := &childControlDefinition{descriptor: kernelDescriptor(t, "test.child_control"), child: lifecycleEchoProgram(t, runtime, "test.controlled_child"), control: test.control}
			program := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: definition, Children: []Program[Payload, Payload]{definition.child.Erase()}, Revision: test.name}))
			handle := controlValue(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
			ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
			defer cancel()
			result := controlValue(handle.Await(ctx))
			if output, err := result.Output(); err != nil || output != 1 || result.Usage().PreparedEffects != 2 {
				t.Fatalf("framework control did not drain: output=%d err=%v usage=%+v", output, err, result.Usage())
			}
			log, _, err := store.Load(ctx, handle.ID())
			if err != nil {
				t.Fatal(err)
			}
			var changed, acknowledged, exited LSN
			for _, entry := range log.Entries {
				switch record := entry.Record.(type) {
				case SignalAdmitted:
					if record.Process != handle.ID() && record.Signal.equal(signal) {
						changed = entry.LSN
					}
				case ChildCanceled:
					if record.Process != handle.ID() && record.EffectID() == (EffectID{Process: handle.ID(), Step: 2}) {
						changed, acknowledged = entry.LSN, entry.LSN
					}
				case EffectSettled:
					if record.ID.Process == handle.ID() && record.ID.Step == 2 && record.Outcome.Status() == SettlementStatusSucceeded {
						acknowledged = entry.LSN
					}
				case Exited:
					if record.Process != handle.ID() {
						exited = entry.LSN
						if record.Termination.Status() != test.status {
							t.Fatalf("child status=%s", record.Termination.Status())
						}
					}
				}
			}
			wantAcknowledged := changed
			if test.status == StatusCompleted {
				wantAcknowledged++
			}
			if changed == 0 || acknowledged != wantAcknowledged || exited <= acknowledged {
				t.Fatalf("unexpected framework change and acknowledgment before Exit: %d/%d/%d", changed, acknowledged, exited)
			}
		})
	}
}

func TestFrameworkControlsCannotActOnAnotherParentsChild(t *testing.T) {
	runtime := kernelRuntime(t, Config{})
	owner := treeFixtureProgram(t, runtime, 1, false, true, Budget{})
	owned := controlValue(runtime.Start(t.Context(), owner, StartRequest[int]{ID: hostStartID()}))
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	child := controlValue(owned.ID().Child(controlValue(ParseChildKey("child-0"))))
	for entry, err := range owned.Observe(ctx, 0) {
		if err != nil {
			t.Fatal(err)
		}
		if step, ok := entry.Record.(Stepped); ok && step.Process == child {
			break
		}
	}
	for _, test := range []struct {
		name    string
		control func(ProcessID) (Effect, error)
	}{
		{"send", func(id ProcessID) (Effect, error) {
			return NewChildSignalEffect(id, controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("unauthorized")), Payload: controlValue(EncodePayload(42))})))
		}},
		{"cancel", func(id ProcessID) (Effect, error) { return NewChildCancelEffect(id, "unauthorized cancellation") }},
	} {
		for _, target := range []string{"another parent", "missing child", "root"} {
			t.Run(test.name+" "+target, func(t *testing.T) {
				definition := &boundaryDefinition{descriptor: kernelDescriptor(t, "test.control_authority"), step: func(_ context.Context, turn Turn) (Transition, error) {
					if turn.Step == 1 {
						recipient := child
						switch target {
						case "missing child":
							recipient = controlValue(turn.Process.Child(controlValue(ParseChildKey("absent"))))
						case "root":
							recipient = turn.Process
						}
						return Yield(0, []Effect{controlValue(test.control(recipient))})
					}
					completion, ok := turn.Messages.At(0).(Completion)
					if !ok || completion.Outcome.Status() != SettlementStatusFailed {
						return Transition{}, errors.New("unauthorized framework operation succeeded")
					}
					failure, _ := completion.Outcome.Failure()
					if failure.Kind() != FailureKindContract || failure.Code() != failureRuntimeChildRequestInvalid.Code() {
						return Transition{}, errors.New("framework rejection lost its contract classification")
					}
					return Complete(1, controlValue(EncodePayload(1)))
				}}
				program := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: definition, Revision: test.name + target}))
				if output, err := runtime.Run(ctx, program, 0); err != nil || output != 1 {
					t.Fatalf("unauthorized operation=%d %v", output, err)
				}
				view := controlValue(owned.Inspect(ctx))
				process, exists := view.Process(child)
				if !exists || process.Status != StatusWaiting || process.Usage.AcceptedMessages != 0 {
					t.Fatalf("foreign operation changed owned child: %+v", process)
				}
			})
		}
	}
	if err := owned.Cancel(ctx, Cancellation{Target: owned.ID(), Reason: "test finished"}); err != nil {
		t.Fatal(err)
	}
	if _, err := owned.Await(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestForeignBuildCannotStartDurableWork(t *testing.T) {
	store := NewMemoryStore()
	runtime := kernelRuntime(t, Config{Store: store})
	other := kernelRuntime(t, Config{Build: "another-build"})
	program := lifecycleEchoProgram(t, other, "test.foreign_build")
	id := hostStartID()
	if _, err := runtime.Start(t.Context(), program, StartRequest[int]{ID: id}); !errors.Is(err, ErrInvalidProgram) {
		t.Fatalf("foreign program admitted: %v", err)
	}
	if _, found, err := store.Load(t.Context(), id.Root()); err != nil || found {
		t.Fatalf("rejected program created a durable root: found=%t error=%v", found, err)
	}
}

func TestStartAndRecoverUseTheContractAndChildrenFrozenAtBind(t *testing.T) {
	runtime := kernelRuntime(t, Config{})
	leaf := &boundaryDefinition{descriptor: kernelDescriptor(t, "test.frozen_leaf"), step: func(context.Context, Turn) (Transition, error) {
		return Complete(0, controlValue(EncodePayload(7)))
	}}
	child := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: leaf, Revision: "one"}))
	parent := &treeFixtureDefinition{descriptor: kernelDescriptor(t, "test.frozen_parent"), children: []Program[Payload, Payload]{child.Erase()}}
	static := []Program[Payload, Payload]{child.Erase()}
	program := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: parent, Children: static, Revision: "one"}))
	static[0] = lifecycleEchoProgram(t, runtime, "test.replacement").Erase()
	parent.descriptor, leaf.descriptor = Descriptor{}, Descriptor{}

	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	handle := controlValue(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
	if got := controlValue(controlValue(handle.Await(ctx)).Output()); got != 1 {
		t.Fatalf("parent received %d child exits", got)
	}
	history := controlValue(runtime.History(ctx, handle.ID()))
	var childExited bool
	for _, entry := range history.Entries {
		if exit, ok := entry.Record.(Exited); ok && exit.Process != handle.ID() {
			output, completed := exit.Termination.Output()
			childExited = completed && controlValue(output.Decode[int]()) == 7
		}
	}
	if !childExited {
		t.Fatal("the originally bound child did not complete")
	}
	if err := runtime.ReleaseTree(ctx, handle.ID()); err != nil {
		t.Fatal(err)
	}
	recovered := controlValue(runtime.Recover(ctx, program, handle.ID()))
	if got := controlValue(controlValue(recovered.Await(ctx)).Output()); got != 1 {
		t.Fatalf("recovered parent received %d child exits", got)
	}
}

func TestInvalidAnswerEnvelopesCannotConsumeTheWait(t *testing.T) {
	runtime := kernelRuntime(t, Config{})
	program := lifecycleEchoProgram(t, runtime, "test.answer_contract")
	handle := controlValue(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	waitForKernelStep(t, ctx, handle, 1)
	before := controlValue(handle.Inspect(ctx)).Head
	for _, test := range []struct {
		name  string
		apply func() error
	}{
		{"zero wait", func() error { return handle.Answer(ctx, WaitKey{}, 42) }},
		{"unknown wait", func() error { return handle.Answer(ctx, controlValue(ParseWaitKey("other")), 42) }},
		{"answer schema", func() error { return handle.Answer(ctx, kernelWait().Key, "wrong type") }},
		{"unencodable answer", func() error { return handle.Answer(ctx, kernelWait().Key, make(chan int)) }},
		{"duplicate answer identity", func() error {
			signal := controlValue(answerSignal(kernelWait().Key, controlValue(EncodePayload(42))))
			_, err := handle.DeliverSignals(ctx, signal, signal)
			return err
		}},
		{"two answers for one wait", func() error {
			first := controlValue(answerSignal(kernelWait().Key, controlValue(EncodePayload(42))))
			second := controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("second-answer")), Wait: first.Wait(), Payload: first.Payload()}))
			_, err := handle.DeliverSignals(ctx, first, second)
			return err
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := test.apply(); err == nil {
				t.Fatal("invalid answer admitted")
			}
			view := controlValue(handle.Inspect(ctx))
			process, _ := view.Process(handle.ID())
			if view.Head != before || len(process.Waits) != 1 || process.Usage.AcceptedMessages != 0 {
				t.Fatal("invalid answer consumed the outstanding wait")
			}
		})
	}
	if err := handle.Answer(ctx, kernelWait().Key, 42); err != nil {
		t.Fatal(err)
	}
	if result := controlValue(handle.Await(ctx)); controlValue(result.Output()) != 42 {
		t.Fatal("valid answer could not complete the untouched wait")
	}
}

func TestTerminationWaitsForAnInFlightReplay(t *testing.T) {
	store := NewMemoryStore()
	runtime := kernelRuntime(t, Config{Store: store})
	var calls atomic.Int32
	replaying, release := make(chan struct{}), make(chan struct{})
	dispatcher := DispatcherFunc(func(context.Context, EffectRequest, DeltaEmitter) (Settlement, error) {
		if calls.Add(1) == 1 {
			return NewSettlement(SettlementStatusUnknown, controlValue(ParsePayload([]byte(`null`))))
		}
		// The replay ignores cancellation, so its settlement arrives only after
		// the Host has terminated the process.
		close(replaying)
		<-release
		return NewSettlement(SettlementStatusSucceeded, controlValue(ParsePayload([]byte(`7`))))
	})
	program := lifecycleCallProgram(t, runtime, replaySameIdentity, dispatcher)
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	handle := controlValue(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
	effect := lifecycleUnknown(t, ctx, handle)
	replayed := make(chan error, 1)
	go func() { replayed <- handle.ReplayUnknownEffect(ctx, effect) }()
	select {
	case <-replaying:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := handle.Cancel(ctx, Cancellation{Target: handle.ID(), Reason: "stop during replay"}); err != nil {
		t.Fatal(err)
	}
	process, found := controlValue(handle.Inspect(ctx)).Process(handle.ID())
	if !found || process.Status != StatusDraining {
		t.Fatalf("process exited while its replay was in flight: %+v", process)
	}
	close(release)
	if err := <-replayed; err != nil {
		t.Fatal(err)
	}
	result := controlValue(handle.Await(ctx))
	if result.Termination().Status() != StatusCanceled || calls.Load() != 2 {
		t.Fatalf("termination=%+v calls=%d", result.Termination(), calls.Load())
	}
	log, found, err := store.Load(ctx, handle.ID())
	if err != nil || !found {
		t.Fatalf("load after replay: found=%t, error=%v", found, err)
	}
	state, err := log.fold(nil)
	if err != nil {
		t.Fatalf("log invalid after a replay settled during termination: %v", err)
	}
	cut := controlValue(state.rootProcess.checkpoint())
	if cut.Inbox.Len() != 0 || len(cut.Pending) != 0 || result.Usage().AcceptedMessages != 1 || state.rootProcess.usage().AcceptedMessages != 1 {
		t.Fatalf("late settlement was not counted exactly once and retired: %+v", cut)
	}
	var settledAt, exitedAt LSN
	for _, entry := range log.Entries {
		switch record := entry.Record.(type) {
		case EffectSettled:
			if record.Outcome.Status() == SettlementStatusSucceeded {
				settledAt = entry.LSN
			}
		case Exited:
			exitedAt = entry.LSN
		}
	}
	if settledAt == 0 || exitedAt <= settledAt {
		t.Fatalf("settled=%d exited=%d, want the replay settled before the Exit", settledAt, exitedAt)
	}
}

func TestRejectedSiblingCancelCannotInterruptDispatch(t *testing.T) {
	runtime := kernelRuntime(t, Config{})
	started := make(chan context.Context, 1)
	release := make(chan struct{})
	worker := lifecycleCallProgram(t, runtime, replayNever, DispatcherFunc(func(ctx context.Context, _ EffectRequest, _ DeltaEmitter) (Settlement, error) {
		started <- ctx
		select {
		case <-ctx.Done():
			return Settlement{}, ctx.Err()
		case <-release:
			return NewSettlement(SettlementStatusSucceeded, nullPayload)
		}
	}))
	requester := &boundaryDefinition{descriptor: kernelDescriptor(t, "test.requester"), step: func(_ context.Context, turn Turn) (Transition, error) {
		switch turn.Step {
		case 1:
			return Yield(0, nil, kernelWait())
		case 2:
			parent, _ := turn.Process.Parent()
			sibling := controlValue(parent.Child(controlValue(ParseChildKey("child-0"))))
			return Yield(1, []Effect{controlValue(NewChildCancelEffect(sibling, "outside my subtree"))})
		default:
			completion := turn.Messages.At(0).(Completion)
			failure, failed := completion.Outcome.Failure()
			if !failed || failure.Code() != failureRuntimeChildRequestInvalid.Code() {
				return Transition{}, errors.New("sibling cancellation was not rejected")
			}
			return Complete(1, controlValue(EncodePayload(1)))
		}
	}}
	sender := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: requester, Revision: "one"}))
	parent := treeFixtureParent(t, runtime, false, Budget{}, worker.Erase(), sender.Erase())
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	handle := controlValue(runtime.Start(ctx, parent, StartRequest[int]{ID: hostStartID()}))
	senderID := controlValue(handle.ID().Child(controlValue(ParseChildKey("child-1"))))
	for entry, err := range handle.Observe(ctx, 0) {
		if err != nil {
			t.Fatal(err)
		}
		if step, ok := entry.Record.(Stepped); ok && step.Process == senderID {
			break
		}
	}
	var dispatch context.Context
	select {
	case dispatch = <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	child, found := runtime.Process(senderID)
	if !found {
		t.Fatal("requester did not start")
	}
	if err := child.Answer(ctx, kernelWait().Key, 1); err != nil {
		t.Fatal(err)
	}
	result := controlValue(child.Await(ctx))
	if result.Termination().Status() != StatusCompleted || dispatch.Err() != nil {
		t.Fatalf("requester=%v sibling dispatch=%v", result.Termination(), dispatch.Err())
	}
	close(release)
	if exits := controlValue(controlValue(handle.Await(ctx)).Output()); exits != 2 {
		t.Fatalf("got %d child exits", exits)
	}
}
