package run

import (
	"context"
	"errors"
	"testing"
)

func TestAnsweredRejectsInvalidQueryBeforeReadingStore(t *testing.T) {
	store := &publicObservationStore{store: NewMemoryStore(), load: func(context.Context, ProcessID) (Log, bool, error) {
		t.Error("invalid answer query reached storage")
		return Log{}, false, ErrInvalidLog
	}}
	runtime := kernelRuntime(t, Config{Store: store})
	process := controlValue(ParseProcessID("answer-query"))
	wait := kernelWait().Key
	payload := controlValue(EncodePayload(42))
	for _, sample := range []struct {
		name    string
		process ProcessID
		wait    WaitKey
		payload Payload
		cause   error
	}{
		{"invalid process", ProcessID{}, wait, payload, ErrInvalidIdentity},
		{"invalid wait", process, WaitKey{}, payload, ErrSignalRejected},
		{"invalid payload", process, wait, Payload{}, ErrInvalidPayload},
	} {
		t.Run(sample.name, func(t *testing.T) {
			answered, err := runtime.Answered(t.Context(), sample.process, sample.wait, sample.payload)
			if answered || !errors.Is(err, sample.cause) {
				t.Fatalf("invalid query: answered=%v error=%v", answered, err)
			}
		})
	}
}

func TestAnsweredConfirmsOnlyAddressedReceipts(t *testing.T) {
	for _, delivery := range []string{"none", "ordinary signal", "answer", "caller-supplied answer ID"} {
		t.Run(delivery, func(t *testing.T) {
			runtime := kernelRuntime(t, Config{})
			program := lifecycleEchoProgram(t, runtime, "test.answer_confirmation")
			ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
			defer cancel()
			handle := controlValue(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
			waitForKernelStep(t, ctx, handle, 1)
			wait, payload := kernelWait().Key, controlValue(EncodePayload(42))
			if answered, err := runtime.Answered(ctx, handle.ID(), wait, payload); answered || err != nil {
				t.Fatalf("unanswered wait: answered=%v error=%v", answered, err)
			}
			switch delivery {
			case "ordinary signal":
				if _, err := handle.DeliverSignals(ctx, controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("ordinary")), Payload: payload}))); err != nil {
					t.Fatal(err)
				}
			case "caller-supplied answer ID":
				_, err := handle.DeliverSignals(ctx, controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("custom")), Wait: wait, Payload: payload})))
				if err != nil {
					t.Fatal(err)
				}
			case "answer":
				if err := handle.Answer(ctx, wait, 42); err != nil {
					t.Fatal(err)
				}
			}
			if delivery != "none" {
				if _, err := handle.Await(ctx); err != nil {
					t.Fatal(err)
				}
			}
			if answered, err := runtime.Answered(ctx, handle.ID(), WaitKey{}, payload); answered || !errors.Is(err, ErrSignalRejected) {
				t.Fatalf("absent wait matched a receipt: answered=%v error=%v", answered, err)
			}
			expectAnswer := delivery == "answer" || delivery == "caller-supplied answer ID"
			if answered, err := runtime.Answered(ctx, handle.ID(), wait, payload); answered != expectAnswer || err != nil {
				t.Fatalf("receipt confirmation: answered=%v error=%v", answered, err)
			}
			if expectAnswer {
				if answered, err := runtime.Answered(ctx, handle.ID(), wait, controlValue(EncodePayload(43))); answered || !errors.Is(err, ErrSignalConflict) {
					t.Fatalf("different answer: answered=%v error=%v", answered, err)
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
	handle := controlValue(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
	waitForKernelStep(t, ctx, handle, 1)
	if err := handle.Pause(ctx, "hold answer in inbox"); err != nil {
		t.Fatal(err)
	}
	key := kernelWait().Key
	custom := controlValue(NewSignal(SignalConfig{
		ID: controlValue(ParseSignalID("caller")), Wait: key, Payload: controlValue(EncodePayload(42)),
	}))
	if accepted, err := handle.DeliverSignals(ctx, custom); err != nil || !accepted {
		t.Fatalf("custom answer admitted=%t error=%v", accepted, err)
	}
	confirm := func() {
		t.Helper()
		before := controlValue(runtime.Inspect(ctx, handle.ID())).Head
		if err := handle.Answer(ctx, key, 42); err != nil {
			t.Errorf("retry of committed answer: %v", err)
		}
		if err := handle.Answer(ctx, key, 43); !errors.Is(err, ErrSignalConflict) {
			t.Errorf("conflicting answer: %v", err)
		}
		differentID := controlValue(answerSignal(key, custom.Payload()))
		if admitted, err := handle.DeliverSignals(ctx, differentID); err == nil || admitted {
			t.Error("raw signal delivery confirmed an ID it never admitted")
		}
		if after := controlValue(runtime.Inspect(ctx, handle.ID())).Head; after != before {
			t.Errorf("confirmation advanced head from %d to %d", before, after)
		}
	}
	confirm()
	if err := handle.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	if got := controlValue(controlValue(handle.Await(ctx)).Output()); got != 42 {
		t.Fatalf("output=%d, want the original answer", got)
	}
	confirm()
}
