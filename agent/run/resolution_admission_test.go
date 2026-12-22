package run

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type resolutionProbe struct {
	*boundaryDefinition
	calls  atomic.Int32
	reject error
}

func (r *resolutionProbe) ValidateResolution(Effect, any, Settlement, Settlement) error {
	r.calls.Add(1)
	return r.reject
}

func TestRestorableRejectsResolutionAfterExitBeforeCallingDefinition(t *testing.T) {
	rt := kernelRuntime(t, Config{})
	probe := &resolutionProbe{boundaryDefinition: &boundaryDefinition{descriptor: kernelDescriptor(t, "test.probe")}}
	program := controlValue(Bind[int, int](rt.Compiler(), BindingConfig{Definition: probe, Revision: "one", Dispatcher: DispatcherFunc(unknownDispatch)}))
	root := hostStartID().Root()
	at := recordedNow()
	value := controlValue(EncodePayload(42))
	start := Started{Process: root, Program: program.ProgramRef(), Input: value, At: at, Limits: DefaultTreeLimits()}
	pending := PendingCheckpoint{Position: EffectPosition{Step: 1}, Effect: controlValue(NewDispatcherEffect(value, replayNever)), Outcome: controlValue(NewSettlement(SettlementStatusUnknown, value))}
	cp := Checkpoint{Processes: []ProcessCheckpoint{{
		Started: start, Progress: ProcessProgress{CommittedSteps: 2}, Terminal: Termination{output: value},
		Pending: []PendingCheckpoint{pending}, ExitedAt: at,
	}}}
	log := Log{Root: root, Entries: []Entry{{LSN: 9, Epoch: 1, Record: cp}}}
	if err := rt.Restorable(t.Context(), program, log); err != nil {
		t.Fatal(err)
	}
	resolved := EffectSettled{ID: pending.Position.ID(root), Outcome: controlValue(NewSettlement(SettlementStatusSucceeded, value)), At: at}
	invalid := integrityAppend(log, resolved)
	err := rt.Restorable(t.Context(), program, invalid)
	if !errors.Is(err, ErrInvalidLog) || !errors.Is(err, ErrProcessFinished) || probe.calls.Load() != 0 {
		t.Fatalf("after exit, validator called %d times, error %v", probe.calls.Load(), err)
	}

	drainingCheckpoint := cp.clone()
	drainingCheckpoint.Processes[0].ExitedAt = time.Time{}
	log.Entries[0].Record = drainingCheckpoint
	probe.reject = errors.New("resolution lacks evidence")
	draining := integrityAppend(log, resolved)
	if err = draining.Validate(); err != nil {
		t.Fatal(err)
	}
	err = rt.Restorable(t.Context(), program, draining)
	if !errors.Is(err, probe.reject) || errors.Is(err, ErrInvalidLog) || probe.calls.Load() != 1 {
		t.Fatalf("valid record lost the definition's error: calls=%d error=%v", probe.calls.Load(), err)
	}
}

func TestValidationRunsOnceBeforeResolutionCommitAndOnceOnRecovery(t *testing.T) {
	for _, origin := range []string{"host", "dispatcher"} {
		t.Run(origin, func(t *testing.T) {
			rt := kernelRuntime(t, Config{})
			def := &resolutionProbe{boundaryDefinition: lifecycleCallDefinition(t, replaySameIdentity)}
			definite := controlValue(NewSettlement(SettlementStatusSucceeded, controlValue(EncodePayload(7))))
			var dispatched atomic.Int32
			dispatch := DispatcherFunc(func(ctx context.Context, request EffectRequest, emit DeltaEmitter) (Settlement, error) {
				if dispatched.Add(1) == 1 {
					return unknownDispatch(ctx, request, emit)
				}
				return definite, nil
			})
			program := controlValue(Bind[int, int](rt.Compiler(), BindingConfig{Definition: def, Revision: "one", Dispatcher: dispatch}))
			ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
			defer cancel()
			handle := controlValue(rt.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
			id := lifecycleUnknown(t, ctx, handle)
			var err error
			if origin == "host" {
				err = handle.ResolveUnknownEffect(ctx, id, definite)
			} else {
				err = handle.ReplayUnknownEffect(ctx, id)
			}
			if err != nil {
				t.Fatal(err)
			}
			result := controlValue(handle.Await(ctx))
			if controlValue(result.Output()) != 7 || def.calls.Load() != 1 {
				t.Fatalf("resolution ran %d validations", def.calls.Load())
			}
			history := controlValue(rt.History(ctx, handle.ID()))
			if err := history.Validate(); err != nil || def.calls.Load() != 1 {
				t.Fatalf("inspection ran the definition: calls=%d err=%v", def.calls.Load(), err)
			}
			if err := rt.Restorable(ctx, program, history); err != nil || def.calls.Load() != 2 {
				t.Fatalf("replay calls=%d err=%v", def.calls.Load(), err)
			}
		})
	}
}

func TestDispatchAdmissionCannotDependOnWhereTheLogWasCut(t *testing.T) {
	store := &integrityStore{}
	rt := kernelRuntime(t, Config{Store: store})
	call := func(dispatcher Dispatcher) Program[int, int] {
		return lifecycleCallProgram(t, rt, replaySameIdentity, dispatcher)
	}
	original := call(DispatcherFunc(unknownDispatch))
	missing := call(nil)
	replacement := call(DispatcherFunc(func(context.Context, EffectRequest, DeltaEmitter) (Settlement, error) {
		return NewSettlement(SettlementStatusSucceeded, controlValue(EncodePayload(7)))
	}))
	if original.ProgramRef() == missing.ProgramRef() || original.ProgramRef() != replacement.ProgramRef() {
		t.Fatal("the presence of a dispatcher must determine the contract independently of its implementation")
	}
	root := hostStartID().Root()
	start := Started{Process: root, Program: original.ProgramRef(), Input: controlValue(EncodePayload(0)), At: recordedNow(), Limits: DefaultTreeLimits()}
	execution := controlValue(original.Definition().Start(start.Input))
	step := Stepped{Process: root, Step: 1, Transition: controlValue(execution.Step(t.Context(), Turn{Process: root, Step: 1})), At: start.At}
	full := Log{Root: root, Entries: controlValue(NewBatch(root, 0, 0, start, Activated{}, step)).Entries()}
	state := controlValue(full.fold(nil))
	cp := Checkpoint{Processes: []ProcessCheckpoint{state.rootProcess.materialize(controlValue(execution.Snapshot()))}}
	cut := Log{Root: root, Entries: controlValue(NewBatch(root, 1, full.Head(), cp)).Entries()}
	for _, log := range []Log{full, cut} {
		if err := rt.Restorable(t.Context(), replacement, log); err != nil {
			t.Fatalf("replacement dispatcher was rejected: %v", err)
		}
		store.log = log
		if _, err := rt.Recover(t.Context(), missing, root); !errors.Is(err, ErrInvalidProgram) || store.appends != 0 {
			t.Fatalf("missing dispatcher reached writer activation: error=%v appends=%d", err, store.appends)
		}
	}
	start.Program = missing.ProgramRef()
	full.Entries[0].Record = start
	if err := full.Validate(); !errors.Is(err, ErrInvalidEffect) {
		t.Fatalf("unbound log accepted an external declaration: %v", err)
	}
	cp.Processes[0].Started = start
	assertCheckpointRejected(t, root, cp)
}
