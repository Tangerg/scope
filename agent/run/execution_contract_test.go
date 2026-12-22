package run

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
)

func TestInvalidStepCandidatesCannotPublishProgress(t *testing.T) {
	for _, test := range []struct {
		name string
		step func(context.Context, Turn) (Transition, error)
	}{
		{"absent transition", func(context.Context, Turn) (Transition, error) { return Transition{}, nil }},
		{"consumes undelivered message", func(context.Context, Turn) (Transition, error) { return Complete(1, controlValue(EncodePayload(0))) }},
		{"wrong output contract", func(context.Context, Turn) (Transition, error) {
			return Complete(0, controlValue(EncodePayload("wrong type")))
		}},
		{"yield without a wake source", func(context.Context, Turn) (Transition, error) { return Yield(0, nil) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := NewMemoryStore()
			runtime := kernelRuntime(t, Config{Store: store})
			program := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{
				Definition: &boundaryDefinition{descriptor: kernelDescriptor(t, "test.invalid_step"), step: test.step}, Revision: "one",
			}))
			handle := controlValue(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
			result := controlValue(handle.Await(t.Context()))
			failure, failed := result.Termination().Failure()
			if !failed || failure.Kind() != FailureKindContract || failure.Code() != failureExecutionTransitionInvalid.Code() {
				t.Fatalf("malformed Step did not fail at its contract: %+v", failure)
			}
			log, _, err := store.Load(t.Context(), handle.ID())
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range log.Entries {
				switch entry.Record.(type) {
				case Stepped:
					t.Fatal("invalid candidate became committed progress")
				}
			}
		})
	}
}

func TestDispatcherEffectWithoutADispatcherRejectsTheWholeStep(t *testing.T) {
	store := NewMemoryStore()
	runtime := kernelRuntime(t, Config{Store: store})
	program := lifecycleCallProgram(t, runtime, replayNever, nil)
	handle := controlValue(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
	result := controlValue(handle.Await(t.Context()))
	failure, failed := result.Termination().Failure()
	if !failed || failure.Kind() != FailureKindContract || failure.Code() != failureExecutionEffectInvalid.Code() {
		t.Fatalf("an undispatchable Effect was admitted: %+v", failure)
	}
	log, _, err := store.Load(t.Context(), handle.ID())
	if err != nil {
		t.Fatal(err)
	}
	if log.Head() != 4 || result.Usage().CommittedSteps != 0 || result.Usage().PreparedEffects != 0 {
		t.Fatalf("an undispatchable Effect committed partial progress: head=%d usage=%+v", log.Head(), result.Usage())
	}
}

func TestNewDispatcherEffectRequiresAPayloadAndAPolicy(t *testing.T) {
	payload := controlValue(ParsePayload([]byte(`0`)))
	if _, err := NewDispatcherEffect(payload, EffectPolicy{}); !errors.Is(err, ErrInvalidEffect) {
		t.Fatalf("an Effect without a replay policy was declared: %v", err)
	}
	if _, err := NewDispatcherEffect(Payload{}, replayNever); !errors.Is(err, ErrInvalidPayload) {
		t.Fatalf("an Effect without a payload was declared: %v", err)
	}
	effect := controlValue(NewDispatcherEffect(payload, replaySameIdentity))
	if !effect.Policy().Equal(replaySameIdentity) || !effect.Payload().Equal(payload) {
		t.Fatalf("declared Effect = %+v", effect)
	}
	if effect.Equal(controlValue(NewDispatcherEffect(payload, replayNever))) {
		t.Fatal("Effects declaring different policies compared equal")
	}
}

func TestDispatchDefectsRemainUncertainUntilExplicitResolution(t *testing.T) {
	cause := errors.New("external response unavailable")
	for _, test := range []struct {
		name     string
		dispatch func(context.Context, EffectRequest, DeltaEmitter) (Settlement, error)
		kind     FailureKind
		code     string
	}{
		{"invalid settlement", func(context.Context, EffectRequest, DeltaEmitter) (Settlement, error) { return Settlement{}, nil }, FailureKindContract, failureRuntimeDispatchSettlementInvalid.Code()},
		{"transport error", func(context.Context, EffectRequest, DeltaEmitter) (Settlement, error) { return Settlement{}, cause }, FailureKindExternal, failureRuntimeDispatchFailed.Code()},
		{"dispatch panic", func(context.Context, EffectRequest, DeltaEmitter) (Settlement, error) { panic(cause) }, FailureKindPanic, failureRuntimeDispatchFailed.Code()},
	} {
		t.Run(test.name, func(t *testing.T) {
			runtime := kernelRuntime(t, Config{})
			program := lifecycleCallProgram(t, runtime, replayNever, DispatcherFunc(test.dispatch))
			handle := controlValue(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
			ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
			defer cancel()
			id := lifecycleUnknown(t, ctx, handle)
			inspection := controlValue(runtime.Inspect(ctx, handle.ID()))
			process, found := inspection.Process(handle.ID())
			if !found || process.Status.Terminal() || len(process.PendingEffects) != 1 || process.Usage.AcceptedMessages != 0 {
				t.Fatalf("uncertain dispatch invented a completion: %+v", process)
			}
			outcome := process.PendingEffects[0].Outcome
			failure, ok := outcome.Interruption()
			if !ok || failure.Kind() != test.kind || failure.Code() != test.code || outcome.Payload().Valid() {
				t.Fatalf("unexpected diagnostic or evidence: %+v", outcome)
			}
			if _, failed := outcome.Failure(); failed {
				t.Fatal("an interrupted dispatch established a definite failure")
			}
			if err := handle.ReplayUnknownEffect(ctx, id); !errors.Is(err, ErrEffectReplayForbidden) {
				t.Fatalf("Never effect was replayed: %v", err)
			}
			if err := handle.ResolveUnknownEffect(ctx, id, controlValue(NewSettlement(SettlementStatusUnknown, nullPayload))); !errors.Is(err, ErrInvalidSettlement) {
				t.Fatalf("an Unknown outcome resolved the Effect: %v", err)
			}
			if err := handle.ResolveUnknownEffect(ctx, id, controlValue(NewSettlement(SettlementStatusSucceeded, controlValue(ParsePayload([]byte(`7`)))))); err != nil {
				t.Fatal(err)
			}
			result := controlValue(handle.Await(ctx))
			if value, err := result.Output(); err != nil || value != 7 || result.Usage().AcceptedMessages != 1 {
				t.Fatalf("definite resolution was not delivered once: value=%d error=%v usage=%+v", value, err, result.Usage())
			}
		})
	}
}

func TestRecoveryUsesTheCommittedReplayPolicy(t *testing.T) {
	for _, replay := range []ReplayPolicy{ReplayPolicyNever, ReplayPolicySameIdentity} {
		t.Run(replay.String(), func(t *testing.T) {
			store := NewMemoryStore()
			cause := errors.New("settlement write interrupted")
			fault := &lifecycleFaultStore{store: store, kind: RecordKindEffectSettled, cause: cause}
			runtime := kernelRuntime(t, Config{Store: fault})
			var dispatches atomic.Int32
			dispatcher := DispatcherFunc(func(context.Context, EffectRequest, DeltaEmitter) (Settlement, error) {
				dispatches.Add(1)
				return NewSettlement(SettlementStatusSucceeded, controlValue(ParsePayload([]byte(`7`))))
			})
			program := lifecycleCallProgram(t, runtime, EffectPolicy{Replay: replay}, dispatcher)
			handle := controlValue(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
			ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
			defer cancel()
			if _, err := handle.Await(ctx); !errors.Is(err, cause) {
				t.Fatal(err)
			}
			replacement := kernelRuntime(t, Config{Store: store})
			recovered := controlValue(replacement.Recover(ctx, program, handle.ID()))
			wantDispatches := int32(2)
			if replay == ReplayPolicyNever {
				wantDispatches = 1
				id := lifecycleUnknown(t, ctx, recovered)
				if err := recovered.ResolveUnknownEffect(ctx, id, controlValue(NewSettlement(SettlementStatusSucceeded, controlValue(ParsePayload([]byte(`7`)))))); err != nil {
					t.Fatal(err)
				}
			}
			if result := controlValue(recovered.Await(ctx)); !result.Valid() || dispatches.Load() != wantDispatches {
				t.Fatalf("recovery changed the committed replay decision: dispatches=%d", dispatches.Load())
			}
		})
	}
}

func TestRepeatedUnknownReplayDoesNotResolveItself(t *testing.T) {
	runtime := kernelRuntime(t, Config{})
	var calls atomic.Int32
	dispatcher := DispatcherFunc(func(context.Context, EffectRequest, DeltaEmitter) (Settlement, error) {
		calls.Add(1)
		return NewSettlement(SettlementStatusUnknown, controlValue(ParsePayload([]byte(`null`))))
	})
	program := lifecycleCallProgram(t, runtime, replaySameIdentity, dispatcher)
	handle := controlValue(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	id := lifecycleUnknown(t, ctx, handle)
	if err := handle.ReplayUnknownEffect(ctx, id); !errors.Is(err, ErrEffectOutcomeUnknown) || calls.Load() != 2 {
		t.Fatalf("unknown replay acknowledgment=%v calls=%d", err, calls.Load())
	}
	if err := handle.ResolveUnknownEffect(ctx, id, controlValue(NewSettlement(SettlementStatusSucceeded, controlValue(ParsePayload([]byte(`7`)))))); err != nil {
		t.Fatal(err)
	}
	if result := controlValue(handle.Await(ctx)); result.Usage().PreparedEffects != 1 || result.Usage().AcceptedMessages != 1 {
		t.Fatalf("replay acquired a second lifecycle: %+v", result.Usage())
	}
}

func TestLocalWorkerCancellationCannotInventHostControl(t *testing.T) {
	store := NewMemoryStore()
	runtime := kernelRuntime(t, Config{Store: store})
	program := treeFixtureProgram(t, runtime, 0, true, false, Budget{})
	started := Started{Process: hostStartID().Root(), Program: program.ProgramRef(), Input: controlValue(EncodePayload(0)), Limits: runtime.limits, At: recordedNow()}
	state := newTreeState(started)
	tree := newTreeRuntime(t.Context(), runtime, state)
	defer tree.cancel()
	if err := tree.append(t.Context(), []Record{started, Activated{}}); err != nil {
		t.Fatal(err)
	}
	tree.stop()
	if err := tree.contextCanceled(); err != nil {
		t.Fatal(err)
	}
	log, _, err := store.Load(t.Context(), started.Process)
	if err != nil || log.Head() != 2 {
		t.Fatalf("local shutdown became durable cancellation: head=%d error=%v", log.Head(), err)
	}
}

func TestWriterFailureJoinsOtherDispatchesWithoutInventingTheirOutcomes(t *testing.T) {
	store := NewMemoryStore()
	cause := errors.New("settlement storage failed")
	fault := &lifecycleFaultStore{store: store, kind: RecordKindEffectSettled, cause: cause}
	runtime := kernelRuntime(t, Config{Store: fault})
	allStarted := make(chan struct{})
	var calls atomic.Int32
	dispatcher := DispatcherFunc(func(ctx context.Context, request EffectRequest, _ DeltaEmitter) (Settlement, error) {
		calls.Add(1)
		if request.ID().Index == 1 {
			close(allStarted)
			<-ctx.Done()
			return Settlement{}, ctx.Err()
		}
		select {
		case <-allStarted:
			return NewSettlement(SettlementStatusSucceeded, controlValue(ParsePayload([]byte(`1`))))
		case <-ctx.Done():
			return Settlement{}, ctx.Err()
		}
	})
	effect := controlValue(NewDispatcherEffect(controlValue(ParsePayload([]byte(`0`))), replayNever))
	definition := &boundaryDefinition{descriptor: kernelDescriptor(t, "test.writer_failure"), step: func(_ context.Context, turn Turn) (Transition, error) {
		if turn.Step == 1 {
			return Yield(0, []Effect{effect, effect})
		}
		if turn.Messages.Len() != 2 {
			return Yield(0, nil)
		}
		return Complete(2, controlValue(EncodePayload(7)))
	}}
	program := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: definition, Dispatcher: dispatcher, Revision: "one"}))
	handle := controlValue(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	_, err := handle.Await(ctx)
	runtimeError, stopped := errors.AsType[*RuntimeError](err)
	if !stopped || !errors.Is(err, cause) || len(runtimeError.PendingEffectIDs()) != 2 || calls.Load() != 2 {
		t.Fatalf("writer failure lost pending dispatch ownership: calls=%d error=%v", calls.Load(), err)
	}
	log, _, err := store.Load(ctx, handle.ID())
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range log.Entries {
		switch entry.Record.(type) {
		case EffectSettled, Exited:
			t.Fatal("stopped writer invented durable outcomes")
		}
	}
	replacement := kernelRuntime(t, Config{Store: store})
	recovered := controlValue(replacement.Recover(ctx, program, handle.ID()))
	unknown := 0
	for entry, err := range replacement.Observe(ctx, recovered.ID(), log.Head()) {
		if err != nil {
			t.Fatal(err)
		}
		if settled, ok := entry.Record.(EffectSettled); ok && settled.Outcome.Status() == SettlementStatusUnknown {
			unknown++
			if unknown == 2 {
				break
			}
		}
	}
	for _, id := range runtimeError.PendingEffectIDs() {
		if err := recovered.ResolveUnknownEffect(ctx, id, controlValue(NewSettlement(SettlementStatusSucceeded, controlValue(ParsePayload([]byte(`1`)))))); err != nil {
			t.Fatal(err)
		}
	}
	result := controlValue(recovered.Await(ctx))
	if controlValue(result.Output()) != 7 || calls.Load() != 2 || result.Usage().PreparedEffects != 2 || result.Usage().AcceptedMessages != 2 {
		t.Fatalf("recovery repeated work or delivered uncertain outcomes: calls=%d usage=%+v", calls.Load(), result.Usage())
	}
}

func TestPauseKeepsAnAlreadyDispatchedStepReplayable(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	definition := &boundaryDefinition{descriptor: kernelDescriptor(t, "test.pause_during_step"), step: func(ctx context.Context, turn Turn) (Transition, error) {
		entered <- struct{}{}
		select {
		case <-release:
			return Complete(0, controlValue(EncodePayload(42)))
		case <-ctx.Done():
			return Transition{}, ctx.Err()
		}
	}}
	runtime := kernelRuntime(t, Config{})
	program := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: definition, Revision: "one"}))
	handle := controlValue(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := handle.Pause(ctx, "hold later steps"); err != nil {
		t.Fatal(err)
	}
	close(release)
	result := controlValue(handle.Await(ctx))
	if value, err := result.Output(); err != nil || value != 42 {
		t.Fatalf("pause invalidated the running step: value=%d error=%v", value, err)
	}
	log := controlValue(runtime.History(ctx, handle.ID()))
	if err := runtime.Restorable(ctx, program, log); err != nil {
		t.Fatal("could not replay a step that finished after the pause", err)
	}
}

func TestRecoveryResumesOnlyUnsettledPositionsInDeclarationOrder(t *testing.T) {
	store := NewMemoryStore()
	rt := kernelRuntime(t, Config{Store: store})
	call := controlValue(NewDispatcherEffect(nullPayload, replayNever))
	transition := controlValue(Yield(0, []Effect{call, call, call, call, call}))
	definition := &boundaryDefinition{descriptor: kernelDescriptor(t, "test.recover-order"), step: func(context.Context, Turn) (Transition, error) { return transition, nil }}
	var calls atomic.Int32
	unknown := controlValue(NewSettlement(SettlementStatusUnknown, nullPayload))
	program := controlValue(Bind[int, int](rt.Compiler(), BindingConfig{Definition: definition, Revision: "one", Dispatcher: DispatcherFunc(func(context.Context, EffectRequest, DeltaEmitter) (Settlement, error) {
		calls.Add(1)
		return unknown, nil
	})}))
	root := hostStartID().Root()
	at := recordedNow()
	start := Started{Process: root, Program: program.ProgramRef(), Input: controlValue(EncodePayload(0)), Limits: DefaultTreeLimits(), At: at}
	step := Stepped{Process: root, Step: 1, Transition: transition, At: at}
	records := []Record{start, Activated{}, step}
	for _, index := range []uint32{3, 1} {
		records = append(records, EffectSettled{ID: EffectID{Process: root, Step: 1, Index: index}, Outcome: unknown, At: at})
	}
	batch := controlValue(NewBatch(root, 0, 0, records...))
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	if err := store.Append(ctx, batch); err != nil {
		t.Fatal(err)
	}
	handle := controlValue(rt.Recover(ctx, program, root))
	if err := handle.Pause(ctx, "inspect recovery"); err != nil {
		t.Fatal(err)
	}
	var resumed []uint32
	for entry, err := range store.Read(ctx, root, LSN(len(records))) {
		if err != nil {
			t.Fatal(err)
		}
		if settled, ok := entry.Record.(EffectSettled); ok {
			resumed = append(resumed, settled.ID.Index)
		}
	}
	if !slices.Equal(resumed, []uint32{0, 2, 4}) || calls.Load() != 0 {
		t.Fatalf("resumed %v, dispatched %d non-replayable effects", resumed, calls.Load())
	}
}
