package run

import (
	"context"
	"errors"
	"testing"
)

func TestAnswerRejectsAnInvalidAnswerBeforeReadingTheStore(t *testing.T) {
	store := &publicObservationStore{store: NewMemoryStore(), load: func(context.Context, ProcessID) (Log, bool, error) {
		t.Error("an invalid answer reached storage")
		return Log{}, false, ErrInvalidLog
	}}
	process := kernelRuntime(t, Config{Store: store}).Process(must(ParseProcessID("answered")))
	if err := process.Answer(t.Context(), WaitID{}, 42); !errors.Is(err, ErrWaitNotPending) {
		t.Fatalf("absent wait: %v", err)
	}
	if err := process.Answer(t.Context(), kernelWait().Key.ID(process.ID()), Payload{}); !errors.Is(err, ErrInvalidPayload) {
		t.Fatalf("absent payload: %v", err)
	}
}

func TestAnswerWithoutAWriterConfirmsOnlyTheAdmittedAnswer(t *testing.T) {
	for _, delivery := range []string{"none", "ordinary signal", "answer", "caller-supplied answer ID"} {
		t.Run(delivery, func(t *testing.T) {
			store := NewMemoryStore()
			runtime := kernelRuntime(t, Config{Store: store})
			program := lifecycleEchoProgram(t, runtime, "test.answer_confirmation")
			ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
			defer cancel()
			handle := must(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
			waitForKernelStep(t, ctx, handle, 1)
			remote := kernelRuntime(t, Config{Store: store}).Process(handle.ID())
			wait, payload := kernelWait().Key, must(EncodePayload(42))
			if err := remote.Answer(ctx, wait.ID(remote.ID()), 42); !errors.Is(err, ErrProcessNotActive) {
				t.Fatalf("unanswered wait: %v", err)
			}
			if err := remote.Answer(ctx, must(ParseWaitKey("another")).ID(remote.ID()), 42); !errors.Is(err, ErrWaitNotPending) {
				t.Fatalf("unoffered wait: %v", err)
			}
			switch delivery {
			case "ordinary signal":
				if _, err := handle.DeliverSignals(ctx, must(NewSignal(SignalConfig{ID: must(ParseSignalID("ordinary")), Payload: payload}))); err != nil {
					t.Fatal(err)
				}
			case "caller-supplied answer ID":
				_, err := handle.DeliverSignals(ctx, must(NewSignal(SignalConfig{ID: must(ParseSignalID("custom")), Wait: wait, Payload: payload})))
				if err != nil {
					t.Fatal(err)
				}
			case "answer":
				if err := handle.Answer(ctx, wait.ID(handle.ID()), 42); err != nil {
					t.Fatal(err)
				}
			}
			if delivery != "none" {
				if _, err := handle.Await(ctx); err != nil {
					t.Fatal(err)
				}
			}
			same, different := remote.Answer(ctx, wait.ID(remote.ID()), 42), remote.Answer(ctx, wait.ID(remote.ID()), 43)
			switch delivery {
			case "none":
				if !errors.Is(same, ErrProcessNotActive) || !errors.Is(different, ErrProcessNotActive) {
					t.Fatalf("a wait nobody answered: %v, %v", same, different)
				}
			case "ordinary signal":
				if !errors.Is(same, ErrProcessFinished) || !errors.Is(different, ErrProcessFinished) {
					t.Fatalf("a Signal without a wait answered one: %v, %v", same, different)
				}
			default:
				if same != nil || !errors.Is(different, ErrSignalConflict) {
					t.Fatalf("the admitted answer: %v, %v", same, different)
				}
			}
		})
	}
}

func TestAnswerConfirmsCustomSignalAcrossConsumptionAndExit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	runtime := kernelRuntime(t, Config{CheckpointInterval: 1})
	program := lifecycleEchoProgram(t, runtime, "test.answer_by_wait")
	handle := must(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
	waitForKernelStep(t, ctx, handle, 1)
	if err := handle.Pause(ctx, "hold answer in inbox"); err != nil {
		t.Fatal(err)
	}
	key := kernelWait().Key
	custom := must(NewSignal(SignalConfig{
		ID: must(ParseSignalID("caller")), Wait: key, Payload: must(EncodePayload(42)),
	}))
	if accepted, err := handle.DeliverSignals(ctx, custom); err != nil || !accepted {
		t.Fatalf("custom answer admitted=%t error=%v", accepted, err)
	}
	confirm := func() {
		t.Helper()
		before := must(runtime.Inspect(ctx, handle.ID())).Head
		if err := handle.Answer(ctx, key.ID(handle.ID()), 42); err != nil {
			t.Errorf("retry of committed answer: %v", err)
		}
		if err := handle.Answer(ctx, key.ID(handle.ID()), 43); !errors.Is(err, ErrSignalConflict) {
			t.Errorf("conflicting answer: %v", err)
		}
		differentID := must(answerSignal(key, custom.Payload()))
		if admitted, err := handle.DeliverSignals(ctx, differentID); err == nil || admitted {
			t.Error("raw signal delivery confirmed an ID it never admitted")
		}
		if after := must(runtime.Inspect(ctx, handle.ID())).Head; after != before {
			t.Errorf("confirmation advanced head from %d to %d", before, after)
		}
	}
	confirm()
	if err := handle.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	if got := must(must(handle.Await(ctx)).Output()); got != 42 {
		t.Fatalf("output=%d, want the original answer", got)
	}
	confirm()
}
