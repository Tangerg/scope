package run

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func TestChildAdmissionReservesCompletionAndExit(t *testing.T) {
	for _, maximum := range []uint64{1, 2} {
		t.Run(strconv.FormatUint(maximum, 10), func(t *testing.T) {
			store := NewMemoryStore()
			runtime := kernelRuntime(t, Config{Store: store, Budget: Budget{Messages: NewQuota(maximum)}})
			program := treeFixtureProgram(t, runtime, 1, false, false, Budget{Messages: NewQuota(0)})
			handle := controlValue(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID(), Input: 0}))
			ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
			defer cancel()
			result := controlValue(handle.Await(ctx))
			log, _, err := store.Load(ctx, handle.ID())
			if err != nil {
				t.Fatal(err)
			}
			children := 0
			for _, entry := range log.Entries {
				if _, ok := entry.Record.(Spawned); ok {
					children++
				}
			}
			if maximum == 1 {
				if result.Termination().Status() != StatusFailed || children != 0 || result.Usage().PreparedEffects != 0 {
					t.Fatalf("incomplete reservation dispatched work: status=%s children=%d usage=%+v", result.Termination().Status(), children, result.Usage())
				}
			} else if output, outputErr := result.Output(); outputErr != nil || output != 1 || children != 1 || result.Usage().AcceptedMessages != 2 {
				t.Fatalf("exact reservation failed: output=%d err=%v children=%d usage=%+v", output, outputErr, children, result.Usage())
			}
		})
	}
}

func TestBindingIdentityOwnsBuildRevisionConfigurationAndChildren(t *testing.T) {
	runtime := kernelRuntime(t, Config{})
	definition := &treeFixtureDefinition{descriptor: kernelDescriptor(t, "test.identity")}
	configuration := map[string]int{"limit": 3}
	bind := func(revision string, value any) Program[int, int] {
		return controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: definition, Revision: revision, Configuration: value}))
	}
	unconfigured := bind("one", nil).ProgramRef()
	if unconfigured != bind("one", json.RawMessage("null")).ProgramRef() || unconfigured == bind("one", []int(nil)).ProgramRef() {
		t.Fatal("configuration identity must distinguish JSON null from an empty array")
	}
	original := bind("one", configuration)
	configuration["limit"] = 7
	if original.ProgramRef() != bind("one", map[string]int{"limit": 3}).ProgramRef() {
		t.Fatal("caller mutation changed frozen configuration identity")
	}
	if original.ProgramRef() == bind("two", map[string]int{"limit": 3}).ProgramRef() || original.ProgramRef() == bind("one", configuration).ProgramRef() {
		t.Fatal("changed declaration reused a ProgramRef")
	}
	other := kernelRuntime(t, Config{Build: "another-build"})
	changed := controlValue(Bind[int, int](other.Compiler(), BindingConfig{Definition: definition, Revision: "one", Configuration: map[string]int{"limit": 3}}))
	if changed.ProgramRef() == original.ProgramRef() {
		t.Fatal("Build did not participate in the reference")
	}
	if _, err := Bind[int, int](runtime.Compiler(), BindingConfig{Definition: definition, Children: []Program[Payload, Payload]{changed.Erase()}, Revision: "one"}); !errors.Is(err, ErrInvalidProgram) {
		t.Fatalf("cross-build child accepted: %v", err)
	}
}

func TestCallbackClassificationCannotPanicAfterTheBoundary(t *testing.T) {
	runtime := kernelRuntime(t, Config{})
	definition := &boundaryDefinition{descriptor: kernelDescriptor(t, "test.hostile_error"), step: func(context.Context, Turn) (Transition, error) {
		return Transition{}, hostileError{}
	}}
	program := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: definition, Revision: "one"}))
	handle := controlValue(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	result := controlValue(handle.Await(ctx))
	failure, ok := result.Termination().Failure()
	if !ok || failure.Kind() != FailureKindPanic {
		t.Fatalf("unsealed error escaped as %+v", failure)
	}
	broken := kernelRuntime(t, Config{Store: hostileStore{}})
	if _, err := broken.Start(ctx, program, StartRequest[int]{ID: hostStartID()}); err == nil {
		t.Fatal("panicking error chain became a successful append")
	}
}

type hostileError struct{}

func (hostileError) Error() string { return "host diagnostic" }
func (hostileError) Unwrap() error { panic("host error traversal") }

type hostileStore struct{}

func (hostileStore) Append(context.Context, Batch) error { return hostileError{} }

func (hostileStore) Load(context.Context, ProcessID) (Log, bool, error) {
	return Log{}, false, nil
}

func (hostileStore) Read(context.Context, ProcessID, LSN) iter.Seq2[Entry, error] {
	return func(func(Entry, error) bool) {}
}

func TestDeltaSequenceSurvivesSameEpochReplay(t *testing.T) {
	deltas := make(chan Delta, 4)
	runtime := kernelRuntime(t, Config{Deltas: deltas})
	effect := controlValue(NewDispatcherEffect(controlValue(ParsePayload(json.RawMessage(`0`))), replaySameIdentity))
	definition := &boundaryDefinition{descriptor: kernelDescriptor(t, "test.delta"), step: func(_ context.Context, turn Turn) (Transition, error) {
		if turn.Step == 1 {
			return Yield(0, []Effect{effect})
		}
		return Complete(uint32(turn.Messages.Len()), controlValue(EncodePayload(1)))
	}}
	var calls atomic.Uint32
	dispatcher := DispatcherFunc(func(_ context.Context, _ EffectRequest, emit DeltaEmitter) (Settlement, error) {
		emit(controlValue(EncodePayload("increment")))
		if calls.Add(1) == 1 {
			return NewSettlement(SettlementStatusUnknown, controlValue(ParsePayload(json.RawMessage(`null`))))
		}
		return NewSettlement(SettlementStatusSucceeded, controlValue(ParsePayload(json.RawMessage(`1`))))
	})
	program := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: definition, Dispatcher: dispatcher, Revision: "one"}))
	handle := controlValue(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	var id EffectID
	for entry, err := range handle.Observe(ctx, 0) {
		if err != nil {
			t.Fatal(err)
		}
		if settled, ok := entry.Record.(EffectSettled); ok && settled.Outcome.Status() == SettlementStatusUnknown {
			id = settled.ID
			break
		}
	}
	if err := handle.ReplayUnknownEffect(ctx, id); err != nil {
		t.Fatal(err)
	}
	result := controlValue(handle.Await(ctx))
	if result.Usage().PreparedEffects != 1 || result.Usage().AcceptedMessages != 1 {
		t.Fatalf("physical replay changed logical usage: %+v", result.Usage())
	}
	first, second := <-deltas, <-deltas
	if first.EffectID() != second.EffectID() || first.Epoch() != second.Epoch() || first.EffectSequence() != 1 || second.EffectSequence() != 2 {
		t.Fatalf("duplicate delta coordinates: %v/%v", first, second)
	}
}

type echoResolutionDefinition struct{ Definition }

func (echoResolutionDefinition) ValidateResolution(effect Effect, _ any, unknown, outcome Settlement) error {
	if unknown.Status() != SettlementStatusUnknown || !outcome.Payload().Equal(effect.Payload()) {
		return ErrInvalidSettlement
	}
	return nil
}

func TestInvalidRedispatchKeepsTheUnknownOutcome(t *testing.T) {
	for _, phase := range []string{"running", "draining"} {
		t.Run(phase, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
			defer cancel()
			runtime := kernelRuntime(t, Config{})
			entered, release := make(chan struct{}), make(chan struct{})
			var calls atomic.Int32
			dispatcher := DispatcherFunc(func(context.Context, EffectRequest, DeltaEmitter) (Settlement, error) {
				if calls.Add(1) == 1 {
					return NewSettlement(SettlementStatusUnknown, controlValue(EncodePayload("still unknown")))
				}
				close(entered)
				select {
				case <-release:
					return NewSettlement(SettlementStatusSucceeded, controlValue(EncodePayload(99)))
				case <-ctx.Done():
					return Settlement{}, ctx.Err()
				}
			})
			base := lifecycleCallProgram(t, runtime, replaySameIdentity, dispatcher)
			program := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{
				Definition: echoResolutionDefinition{base.Definition()}, Dispatcher: dispatcher, Revision: "echo",
			}))
			handle := controlValue(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
			id := lifecycleUnknown(t, ctx, handle)
			correct := controlValue(NewSettlement(SettlementStatusSucceeded, controlValue(EncodePayload(0))))
			head := controlValue(handle.Inspect(ctx)).Head
			reply := make(chan error, 1)
			go func() { reply <- handle.ReplayUnknownEffect(ctx, id) }()
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if err := handle.ResolveUnknownEffect(ctx, id, correct); !errors.Is(err, ErrEffectNotPending) {
				t.Fatalf("resolution during replay: %v", err)
			}
			if err := handle.ReplayUnknownEffect(ctx, id); !errors.Is(err, ErrEffectNotPending) {
				t.Fatalf("second concurrent replay: %v", err)
			}
			if got := controlValue(handle.Inspect(ctx)).Head; got != head || calls.Load() != 2 {
				t.Fatalf("concurrent commands advanced the log from %d to %d or dispatched again: %d calls", head, got, calls.Load())
			}
			if phase == "draining" {
				if err := handle.Cancel(ctx, Cancellation{Target: handle.ID(), Reason: "stop during replay"}); err != nil {
					t.Fatal(err)
				}
			}
			close(release)
			if err := <-reply; !errors.Is(err, ErrInvalidSettlement) {
				t.Fatalf("replay accepted a different outcome: %v", err)
			}
			view, _ := controlValue(handle.Inspect(ctx)).Process(handle.ID())
			if len(view.PendingEffects) != 1 || !view.PendingEffects[0].Outcome.Payload().Equal(controlValue(EncodePayload("still unknown"))) {
				t.Fatalf("lost original evidence: %+v", view.PendingEffects)
			}
			if phase == "draining" {
				if result := controlValue(handle.Await(ctx)); result.Termination().Status() != StatusCanceled {
					t.Fatalf("drain ended with %s", result.Termination().Status())
				}
				return
			}
			if err := handle.ResolveUnknownEffect(ctx, id, correct); err != nil {
				t.Fatal(err)
			}
			if result := controlValue(handle.Await(ctx)); result.Termination().Status() != StatusCompleted {
				t.Fatalf("correction ended with %s", result.Termination().Status())
			}
		})
	}
}

func TestContinueDoesNotWaitForUnrelatedPendingWork(t *testing.T) {
	runtime := kernelRuntime(t, Config{})
	continued := make(chan struct{})
	definition := &boundaryDefinition{descriptor: kernelDescriptor(t, "test.continue"), step: func(_ context.Context, turn Turn) (Transition, error) {
		switch turn.Step {
		case 1:
			return Continue(0, controlValue(NewDispatcherEffect(controlValue(ParsePayload(json.RawMessage(`0`))), replayNever)))
		case 2:
			close(continued)
			return Yield(0, nil, kernelWait())
		default:
			return Complete(uint32(turn.Messages.Len()), controlValue(EncodePayload(1)))
		}
	}}
	dispatcher := DispatcherFunc(func(ctx context.Context, _ EffectRequest, _ DeltaEmitter) (Settlement, error) {
		select {
		case <-continued:
			return NewSettlement(SettlementStatusSucceeded, controlValue(ParsePayload(json.RawMessage(`0`))))
		case <-ctx.Done():
			return Settlement{}, ctx.Err()
		}
	})
	program := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: definition, Dispatcher: dispatcher, Revision: "one"}))
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	if result, err := runtime.Run(ctx, program, 0); err != nil || result != 1 {
		t.Fatalf("Continue waited for unrelated work: output=%d error=%v", result, err)
	}
}

func TestYieldDoesNotSpinOnUnconsumedMessages(t *testing.T) {
	runtime := kernelRuntime(t, Config{})
	unexpectedStep := make(chan struct{}, 1)
	definition := &boundaryDefinition{descriptor: kernelDescriptor(t, "test.yield"), step: func(_ context.Context, turn Turn) (Transition, error) {
		if turn.Messages.Len() == 2 {
			return Complete(2, controlValue(EncodePayload(2)))
		}
		if turn.Step > 2 {
			unexpectedStep <- struct{}{}
		}
		return Yield(0, nil, kernelWait())
	}}
	program := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: definition, Revision: "one"}))
	handle := controlValue(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	waitForKernelStep(t, ctx, handle, 1)
	if _, err := handle.DeliverSignals(ctx, controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("first")), Payload: controlValue(EncodePayload(1))}))); err != nil {
		t.Fatal(err)
	}
	waitForKernelStep(t, ctx, handle, 2)
	const quietWindow = 30 * time.Millisecond
	select {
	case <-unexpectedStep:
		t.Fatal("Yield reprocessed an unchanged inbox")
	case <-time.After(quietWindow):
	}
	if _, err := handle.DeliverSignals(ctx, controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("second")), Payload: controlValue(EncodePayload(2))}))); err != nil {
		t.Fatal(err)
	}
	result := controlValue(handle.Await(ctx))
	if output, err := result.Output(); err != nil || output != 2 || result.Usage().CommittedSteps != 3 {
		t.Fatalf("Yield lost the unconsumed prefix: output=%d err=%v usage=%+v", output, err, result.Usage())
	}
}

func TestWaitAnswerDuringStepDoesNotReopenOrRejectTheWait(t *testing.T) {
	runtime := kernelRuntime(t, Config{})
	entered, release := make(chan struct{}), make(chan struct{})
	definition := &boundaryDefinition{descriptor: kernelDescriptor(t, "test.concurrent_answer"), step: func(ctx context.Context, turn Turn) (Transition, error) {
		switch turn.Step {
		case 1:
			return Yield(0, nil, kernelWait())
		case 2:
			close(entered)
			select {
			case <-release:
				return Yield(uint32(turn.Messages.Len()), nil, kernelWait())
			case <-ctx.Done():
				return Transition{}, ctx.Err()
			}
		default:
			signal := turn.Messages.At(0).(Signal)
			return Complete(1, signal.Payload())
		}
	}}
	program := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: definition, Revision: "one"}))
	handle := controlValue(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	waitForKernelStep(t, ctx, handle, 1)
	if _, err := handle.DeliverSignals(ctx, controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("steering")), Payload: controlValue(EncodePayload(0))}))); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := handle.Answer(ctx, kernelWait().Key, 42); err != nil {
		t.Fatal(err)
	}
	close(release)
	result := controlValue(handle.Await(ctx))
	if output, err := result.Output(); err != nil || output != 42 {
		t.Fatalf("concurrent answer changed the transition: output=%d error=%v", output, err)
	}
	view := controlValue(handle.Inspect(ctx))
	if process, _ := view.Process(handle.ID()); len(process.Waits) != 0 {
		t.Fatal("the answered wait reopened")
	}
}

func waitForKernelStep(t *testing.T, ctx context.Context, handle *Handle[int], step uint64) {
	t.Helper()
	for entry, err := range handle.Observe(ctx, 0) {
		if err != nil {
			t.Fatal(err)
		}
		if stepped, ok := entry.Record.(Stepped); ok && stepped.Process == handle.ID() && stepped.Step == step {
			return
		}
	}
	t.Fatalf("step %d was never committed", step)
}

func TestChildStartResultIsTheOneCodecOfChildStartOutcomes(t *testing.T) {
	child := controlValue(ParseProcessID("root/child"))
	failure := controlValue(NewFailure(FailureKindContract, "test.rejected", "rejected"))
	root := integrityInitialLog(t).Entries[0].Record.(Started)
	spawned := Spawned{Process: child, Program: root.Program, Position: EffectPosition{Step: 1}, At: root.At}
	if got, _, err := controlValue(spawned.Settlement()).Outcome.ChildStartResult(); err != nil || got != child {
		t.Fatalf("started child = %v, %v", got, err)
	}
	if got, rejection, err := controlValue(NewFailedSettlement(failure, Payload{})).ChildStartResult(); err != nil || got.Valid() || rejection != failure {
		t.Fatalf("rejection = %v %v, %v", got, rejection, err)
	}
	unknown := controlValue(NewSettlement(SettlementStatusUnknown, nullPayload))
	if _, _, err := unknown.ChildStartResult(); !errors.Is(err, ErrInvalidSettlement) {
		t.Fatalf("an unknown child start produced a result: %v", err)
	}
}
