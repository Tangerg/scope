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

func TestLogRejectsAResolutionAfterExit(t *testing.T) {
	root := hostStartID().Root()
	at := recordedNow()
	value := must(EncodePayload(42))
	log := integrityInitialLog(t)
	start := log.Entries[0].Record.(Started)
	start.Process, start.Input = root, value
	pending := EffectCheckpoint{Position: EffectPosition{Step: 1}, Effect: must(NewDispatcherEffect(value, replayNever)), Outcome: must(NewSettlement(SettlementStatusUnknown, value))}
	exited := Checkpoint{StartedProcesses: 1, Processes: []ProcessCheckpoint{{
		Started: start, Progress: ProcessProgress{CommittedSteps: 2}, Terminal: Termination{output: value},
		Pending: []EffectCheckpoint{pending}, ExitedAt: at,
	}}}
	cut := Log{Root: root, Entries: []Entry{{LSN: 9, Epoch: 1, Record: exited}}}
	resolved := EffectSettled{ID: pending.Position.ID(root), Outcome: must(NewSettlement(SettlementStatusSucceeded, value)), At: at}
	if err := integrityAppend(cut, resolved).Validate(); !errors.Is(err, ErrInvalidLog) || !errors.Is(err, ErrProcessFinished) {
		t.Fatalf("resolution after exit: %v", err)
	}
	draining := exited.clone()
	draining.Processes[0].ExitedAt = time.Time{}
	cut.Entries[0].Record = draining
	if err := integrityAppend(cut, resolved).Validate(); err != nil {
		t.Fatalf("resolution before exit: %v", err)
	}
}

func TestResolutionIsValidatedOnceBeforeItCommits(t *testing.T) {
	for _, origin := range []string{"host", "dispatcher"} {
		t.Run(origin, func(t *testing.T) {
			runtime := kernelRuntime(t, Config{})
			probe := &resolutionProbe{boundaryDefinition: lifecycleCallDefinition(t, replaySameIdentity)}
			definite := must(NewSettlement(SettlementStatusSucceeded, must(EncodePayload(7))))
			var dispatched atomic.Int32
			dispatch := DispatcherFunc(func(ctx context.Context, request EffectRequest, emit DeltaEmitter) (Settlement, error) {
				if dispatched.Add(1) == 1 {
					return unknownDispatch(ctx, request, emit)
				}
				return definite, nil
			})
			program := must(runtime.Build().Bind[int, int](BindingConfig{Definition: probe, Revision: "one", Dispatcher: dispatch}))
			ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
			defer cancel()
			handle := must(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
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
			result := must(handle.Await(ctx))
			if must(result.Output()) != 7 || probe.calls.Load() != 1 {
				t.Fatalf("resolution ran %d validations", probe.calls.Load())
			}
			history := must(runtime.History(ctx, handle.ID()))
			if err := history.Validate(); err != nil || probe.calls.Load() != 1 {
				t.Fatalf("inspection ran the definition: calls=%d err=%v", probe.calls.Load(), err)
			}
			probe.reject = errors.New("the evidence is no longer available")
			if err := runtime.VerifyRecovery(ctx, program, history); err != nil || probe.calls.Load() != 1 {
				t.Fatalf("recovery judged a committed resolution again: calls=%d err=%v", probe.calls.Load(), err)
			}
		})
	}
}

func TestDispatchAdmissionCannotDependOnWhereTheLogWasCut(t *testing.T) {
	store := &integrityStore{}
	runtime := kernelRuntime(t, Config{Store: store})
	call := func(dispatcher Dispatcher) Program[int, int] {
		return lifecycleCallProgram(t, runtime, replaySameIdentity, dispatcher)
	}
	original := call(DispatcherFunc(unknownDispatch))
	missing := call(nil)
	replacement := call(DispatcherFunc(func(context.Context, EffectRequest, DeltaEmitter) (Settlement, error) {
		return NewSettlement(SettlementStatusSucceeded, must(EncodePayload(7)))
	}))
	if original.Ref() == missing.Ref() || original.Ref() != replacement.Ref() {
		t.Fatal("the presence of a dispatcher must determine the contract independently of its implementation")
	}
	root := hostStartID().Root()
	start := Started{Process: root, Program: original.Ref(), Input: must(EncodePayload(0)), At: recordedNow(), Limits: DefaultTreeLimits()}
	execution := must(original.Definition().Start(start.Input))
	step := Stepped{Process: root, Step: 1, Transition: must(execution.Step(t.Context(), Turn{Process: root, Step: 1})), At: start.At}
	full := Log{Root: root, Entries: must(NewBatch(root, 0, 0, start, newActivation(), step)).Entries()}
	state := must(full.fold(nil))
	checkpoint := Checkpoint{StartedProcesses: 1, Processes: []ProcessCheckpoint{state.rootProcess.materialize(must(execution.Snapshot()))}}
	cut := Log{Root: root, Entries: must(NewBatch(root, 1, full.Head(), checkpoint)).Entries()}
	for _, log := range []Log{full, cut} {
		if err := runtime.VerifyRecovery(t.Context(), replacement, log); err != nil {
			t.Fatalf("replacement dispatcher was rejected: %v", err)
		}
		store.log = log
		if _, err := runtime.Recover(t.Context(), missing, root); !errors.Is(err, ErrInvalidProgram) || store.appends != 0 {
			t.Fatalf("missing dispatcher reached writer activation: error=%v appends=%d", err, store.appends)
		}
	}
	start.Program = missing.Ref()
	full.Entries[0].Record = start
	if err := full.Validate(); !errors.Is(err, ErrInvalidEffect) {
		t.Fatalf("unbound log accepted an external declaration: %v", err)
	}
}
