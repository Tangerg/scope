package run

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/Tangerg/scope/jsonschema"
)

func TestWaitIdentitySurvivesWithdrawalAndCheckpointCuts(t *testing.T) {
	for _, withdrawn := range []bool{false, true} {
		for _, checkpointed := range []bool{false, true} {
			t.Run(fmt.Sprintf("withdrawn=%t/checkpoint=%t", withdrawn, checkpointed), func(t *testing.T) {
				log := integrityInitialLog(t)
				started := log.Entries[0].Record.(Started)
				original := kernelWait()
				log = integrityAppend(log, Stepped{Process: log.Root, Step: 1, Transition: controlValue(Yield(0, nil, original)), At: recordedNow()})
				step := uint64(2)
				if withdrawn {
					other := original
					other.Key = controlValue(ParseWaitKey("another-question"))
					signal := controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("withdraw")), Payload: started.Input}))
					log = integrityAppend(log, SignalAdmitted{Process: log.Root, Signal: signal, At: started.At},
						Stepped{Process: log.Root, Step: step, Delivered: 1, Transition: controlValue(Yield(1, nil, other)), At: recordedNow()})
					step++
				}
				if checkpointed {
					state := controlValue(log.fold(nil))
					checkpoint := Checkpoint{Processes: []ProcessCheckpoint{
						state.rootProcess.materialize(controlValue(NewExecutionState("fixture", started.Input))),
					}}
					kind, encoded, err := EncodeRecord(checkpoint)
					if err != nil {
						t.Fatal(err)
					}
					decoded := controlValue(DecodeRecord(kind, encoded))
					log.Entries = []Entry{{LSN: log.Head() + 1, Epoch: log.Epoch(), Record: decoded}}
				}
				signal := controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("redeclare")), Payload: started.Input}))
				log = integrityAppend(log, SignalAdmitted{Process: log.Root, Signal: signal, At: started.At})
				for _, test := range []struct {
					name   string
					change func(*Wait)
				}{
					{name: "same contract"},
					{name: "question", change: func(w *Wait) { w.Question = controlValue(EncodePayload("Different action?")) }},
					{name: "answer schema", change: func(w *Wait) { w.AnswerSchema = controlValue(jsonschema.For[string]()) }},
					{name: "missing schema", change: func(w *Wait) { w.AnswerSchema = jsonschema.Schema{} }},
					{name: "answer size", change: func(w *Wait) { w.MaxAnswerBytes++ }},
				} {
					t.Run(test.name, func(t *testing.T) {
						candidate := original
						if test.change != nil {
							test.change(&candidate)
						}
						proposed := integrityAppend(log, Stepped{Process: log.Root, Step: step, Delivered: 1,
							Transition: controlValue(Yield(1, nil, candidate)), At: recordedNow()})
						if test.change != nil {
							if err := proposed.Validate(); !errors.Is(err, ErrInvalidLog) {
								t.Fatalf("changed wait identity survived admission: %v", err)
							}
							return
						}
						state := controlValue(proposed.fold(nil))
						waits := state.rootProcess.pendingWaits()
						if len(waits) != 1 || !waits[0].equal(original) {
							t.Fatalf("same contract did not reopen its original wait: %+v", waits)
						}
						answer := SignalAdmitted{Process: log.Root, Signal: controlValue(answerSignal(original.Key, controlValue(EncodePayload(42)))), At: started.At}
						if err := integrityAppend(proposed, answer).Validate(); err != nil {
							t.Fatalf("reintroduced original contract rejected its answer: %v", err)
						}
					})
				}
			})
		}
	}
}

func TestRecoveredProcessCannotRedirectAnOutstandingAnswer(t *testing.T) {
	store := NewMemoryStore()
	original := kernelWait()
	other := original
	other.Key = controlValue(ParseWaitKey("another-question"))
	changed := original
	changed.Question = controlValue(EncodePayload("Approve a different action?"))
	definition := &boundaryDefinition{descriptor: kernelDescriptor(t, "test.wait_identity"), step: func(_ context.Context, turn Turn) (Transition, error) {
		switch turn.Step {
		case 1:
			return Yield(0, nil, original)
		case 2:
			return Yield(uint32(turn.Messages.Len()), nil, other)
		default:
			return Yield(uint32(turn.Messages.Len()), nil, changed)
		}
	}}
	runtime := kernelRuntime(t, Config{Store: store, CheckpointInterval: 1})
	program := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: definition, Revision: "one"}))
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	handle := controlValue(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
	waitForKernelStep(t, ctx, handle, 1)
	if _, err := handle.DeliverSignals(ctx, controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("withdraw")), Payload: controlValue(EncodePayload(0))}))); err != nil {
		t.Fatal(err)
	}
	var captured bool
	for entry, err := range runtime.Observe(ctx, handle.ID(), 0) {
		if err != nil {
			t.Fatal(err)
		}
		if checkpoint, ok := entry.Record.(Checkpoint); ok && checkpoint.Processes[0].Progress.CommittedSteps == 2 {
			captured = true
			break
		}
	}
	if !captured {
		t.Fatal("withdrawn identity was never checkpointed")
	}
	if err := runtime.Close(ctx); err != nil {
		t.Fatal(err)
	}
	replacement := kernelRuntime(t, Config{Store: recoveryCutStore{MemoryStore: store}})
	recovered := controlValue(replacement.Recover(ctx, program, handle.ID()))
	if err := recovered.Answer(ctx, original.Key, 42); !errors.Is(err, ErrSignalRejected) {
		t.Fatalf("withdrawn wait accepted an answer: %v", err)
	}
	if _, err := recovered.DeliverSignals(ctx, controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("reintroduce")), Payload: controlValue(EncodePayload(0))}))); err != nil {
		t.Fatal(err)
	}
	result := controlValue(recovered.Await(ctx))
	failure, failed := result.Termination().Failure()
	if !failed || failure.Kind() != FailureKindContract {
		t.Fatalf("changed question was published under the old key: %+v", result.Termination())
	}
}

func TestWaitContractEndsWhenItsAnswerLeavesTheInbox(t *testing.T) {
	log := integrityInitialLog(t)
	started := log.Entries[0].Record.(Started)
	wait := kernelWait()
	answer := controlValue(answerSignal(wait.Key, controlValue(EncodePayload(42))))
	offer := controlValue(Yield(0, nil, wait))
	log = integrityAppend(log,
		Stepped{Process: log.Root, Step: 1, Transition: offer, At: started.At},
		SignalAdmitted{Process: log.Root, Signal: answer, At: started.At})
	cut := func(log Log) (Log, ProcessCheckpoint) {
		t.Helper()
		state := controlValue(log.fold(nil))
		record := state.rootProcess.materialize(controlValue(NewExecutionState("fixture", started.Input)))
		kind, encoded, err := EncodeRecord(Checkpoint{Processes: []ProcessCheckpoint{record}})
		if err != nil {
			t.Fatal(err)
		}
		return Log{Root: log.Root, Entries: []Entry{{LSN: log.Head() + 1, Epoch: log.Epoch(), Record: controlValue(DecodeRecord(kind, encoded))}}}, record
	}
	queued, cp := cut(log)
	if len(cp.PriorReceipts) != 0 || len(cp.Waits) != 1 || cp.Waits[0].Pending || !cp.Waits[0].Wait.equal(wait) {
		t.Fatal("the inbox lost the contract that admitted its answer")
	}
	receipts := controlValue(queued.fold(nil)).rootProcess.receipts
	if receipts.byID[answer.ID()] != answer.receipt || !receipts.answered(answer.Wait()) {
		t.Fatal("restoring a queued answer lost its retry identity")
	}
	missing := cp
	missing.Waits = nil
	assertCheckpointRejected(t, log.Root, Checkpoint{Processes: []ProcessCheckpoint{missing}})
	next := kernelWait()
	next.Key = controlValue(ParseWaitKey("next"))
	after := integrityAppend(queued, Stepped{Process: log.Root, Step: 2, Delivered: 1, Transition: controlValue(Yield(1, nil, next)), At: started.At})
	restored, cp := cut(after)
	if len(cp.Waits) != 1 || !cp.Waits[0].Pending || !cp.Waits[0].Wait.equal(next) || len(cp.PriorReceipts) != 1 || cp.PriorReceipts[0] != answer.receipt {
		t.Fatal("a consumed answer needs only its receipt alongside the next question")
	}
	if err := restored.Validate(); err != nil {
		t.Fatal(err)
	}
	retained := cp
	retained.Waits = []WaitCheckpoint{{Wait: wait}, cp.Waits[0]}
	assertCheckpointRejected(t, log.Root, Checkpoint{Processes: []ProcessCheckpoint{retained}})
	wake := controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("wake")), Payload: started.Input}))
	for _, base := range []Log{after, restored} {
		reuse := integrityAppend(base, SignalAdmitted{Process: base.Root, Signal: wake, At: started.At},
			Stepped{Process: base.Root, Step: 3, Delivered: 1, Transition: controlValue(Yield(1, nil, wait)), At: started.At})
		if !errors.Is(reuse.Validate(), ErrInvalidTransition) {
			t.Fatal("consumed wait was reintroduced")
		}
	}
}

func TestYieldOrdersWaitsByKeyAndOnlyReoffersUnseenAnswers(t *testing.T) {
	log := integrityInitialLog(t)
	first, second := kernelWait(), kernelWait()
	second.Key = controlValue(ParseWaitKey("second"))
	waits := []Wait{second, first}
	offer := controlValue(Yield(0, nil, waits...))
	if waits[0].Key != second.Key || !offer.equal(controlValue(Yield(0, nil, first, second))) || offer.Waits()[0].Key != first.Key {
		t.Fatal("a wait set depends on declaration order or reordered its caller's slice")
	}
	if _, err := Yield(0, nil, first, second, first); !errors.Is(err, ErrInvalidTransition) {
		t.Fatal("duplicate key admitted", err)
	}
	body := controlValue(EncodePayload(transitionWire{Kind: TransitionKindYield, Consumed: new(uint32), Waits: waits}))
	if _, err := body.Decode[Transition](); !errors.Is(err, ErrInvalidTransition) {
		t.Fatal("unsorted wait keys restored", err)
	}
	answer := func(wait Wait) SignalAdmitted {
		return SignalAdmitted{Process: log.Root, Signal: controlValue(answerSignal(wait.Key, controlValue(EncodePayload(42)))), At: recordedNow()}
	}
	log = integrityAppend(log, Stepped{Process: log.Root, Step: 1, Transition: offer, At: recordedNow()}, answer(first), answer(second))
	// Only the first answer was in the Step's snapshot.
	next := func(wait Wait) Log {
		return integrityAppend(log, Stepped{Process: log.Root, Step: 2, Delivered: 1, Transition: controlValue(Yield(1, nil, wait)), At: recordedNow()})
	}
	if err := next(first).Validate(); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("the late answer for another key hid a reuse: %v", err)
	}
	view := controlValue(next(second).Inspect())
	if len(view.Processes[0].Waits) != 0 || view.Processes[0].Status != StatusRunning {
		t.Fatal("a late answer must wake the process without reopening the wait")
	}
}
