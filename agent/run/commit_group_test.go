package run

import (
	"context"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// heldStore blocks the first append that holds the given record kind, so a
// test can let results arrive behind it.
type heldStore struct {
	*MemoryStore
	kind    RecordKind
	entered chan struct{}
	release chan struct{}
	batches [][]RecordKind
}

func newHeldStore(kind RecordKind) *heldStore {
	return &heldStore{MemoryStore: NewMemoryStore(), kind: kind, entered: make(chan struct{}), release: make(chan struct{})}
}

func (h *heldStore) Append(ctx context.Context, batch Batch) error {
	var kinds []RecordKind
	for _, entry := range batch.Entries() {
		kinds = append(kinds, entry.Record.recordKind())
	}
	h.batches = append(h.batches, kinds)
	if h.entered != nil && slices.Contains(kinds, h.kind) {
		close(h.entered)
		h.entered = nil
		<-h.release
	}
	return h.MemoryStore.Append(ctx, batch)
}

func TestResultsThatArriveDuringAnAppendShareTheNext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := newHeldStore(RecordKindEffectSettled)
		entered := store.entered
		runtime := kernelRuntime(t, Config{Store: store})
		program := must(runtime.Build().Bind[int, int](BindingConfig{
			Definition: &boundaryDefinition{descriptor: kernelDescriptor(t, "test.group"), step: func(_ context.Context, turn Turn) (Transition, error) {
				if turn.Step > 1 {
					if turn.Messages.Len() < 4 {
						return Yield(0, nil)
					}
					return Complete(4, must(EncodePayload(1)))
				}
				var effects []Effect
				for i := range 4 {
					effects = append(effects, must(NewDispatcherEffect(must(EncodePayload(i)), replayNever)))
				}
				return Yield(0, effects)
			}},
			Dispatcher: DispatcherFunc(func(_ context.Context, request EffectRequest, _ DeltaEmitter) (Settlement, error) {
				if request.ID().Position().Index > 0 {
					<-entered
				}
				return NewSettlement(SettlementStatusSucceeded, request.Effect().Payload())
			}), Revision: "group",
		}))
		handle := must(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
		synctest.Wait()
		close(store.release)
		must(handle.Await(t.Context()))
		settled := RecordKindEffectSettled
		if first := slices.IndexFunc(store.batches, func(kinds []RecordKind) bool { return slices.Contains(kinds, settled) }); len(store.batches[first]) != 1 || !slices.Equal(store.batches[first+1], []RecordKind{settled, settled, settled}) {
			t.Fatalf("settlements that waited together did not commit together: %v", store.batches)
		}
		if last := store.batches[len(store.batches)-1]; !slices.Equal(last, []RecordKind{RecordKindStepped, RecordKindExited}) {
			t.Fatalf("a Process with nothing left to drain exited apart from its last Step: %v", last)
		}
		if err := runtime.VerifyRecovery(t.Context(), program, must(runtime.History(t.Context(), handle.ID()))); err != nil {
			t.Fatal(err)
		}
	})
}

func TestACanceledChildStartsNoWorkFromAWaitingStep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := newHeldStore(RecordKindSignalAdmitted)
		runtime := kernelRuntime(t, Config{Store: store})
		cancelChild, finishStep := make(chan struct{}), make(chan struct{})
		child := must(runtime.Build().Bind[int, int](BindingConfig{
			Definition: &boundaryDefinition{descriptor: kernelDescriptor(t, "test.canceled"), step: func(context.Context, Turn) (Transition, error) {
				<-finishStep
				return Yield(0, []Effect{must(NewDispatcherEffect(must(EncodePayload(0)), replayNever))})
			}},
			Dispatcher: DispatcherFunc(func(context.Context, EffectRequest, DeltaEmitter) (Settlement, error) {
				t.Error("a canceled child dispatched an Effect")
				return NewSettlement(SettlementStatusSucceeded, must(EncodePayload(0)))
			}), Revision: "group",
		}))
		key := must(ParseChildKey("child"))
		parent := must(runtime.Build().Bind[int, int](BindingConfig{
			Children: []Program[Payload, Payload]{child.Erase()},
			Definition: &boundaryDefinition{descriptor: kernelDescriptor(t, "test.canceling"), step: func(_ context.Context, turn Turn) (Transition, error) {
				consumed := turn.Messages.Len()
				for _, message := range turn.Messages.All {
					if _, exited := message.(Exit); exited {
						return Complete(consumed, must(EncodePayload(1)))
					}
				}
				switch turn.Step {
				case 1:
					return Continue(0, must(NewChildStartEffect(ChildSpec{Key: key, Program: child.Ref(), Input: must(EncodePayload(0))})))
				case 2:
					<-cancelChild
					return Yield(consumed, []Effect{must(NewChildCancelEffect(must(turn.Process.Child(key)), "no longer needed"))})
				default:
					return Yield(consumed, nil)
				}
			}}, Revision: "group",
		}))
		handle := must(runtime.Start(t.Context(), parent, StartRequest[int]{ID: hostStartID()}))
		synctest.Wait()
		signaled := make(chan error, 1)
		go func() {
			signal := must(NewSignal(SignalConfig{ID: must(ParseSignalID("hold")), Payload: must(EncodePayload(0))}))
			_, err := handle.DeliverSignals(t.Context(), signal)
			signaled <- err
		}()
		synctest.Wait()
		close(cancelChild)
		synctest.Wait()
		close(finishStep)
		synctest.Wait()
		close(store.release)
		if err := <-signaled; err != nil {
			t.Fatal(err)
		}
		must(handle.Await(t.Context()))
		childID := must(handle.ID().Child(key))
		for _, entry := range must(runtime.History(t.Context(), handle.ID())).Entries {
			if step, ok := entry.Record.(Stepped); ok && step.Process == childID {
				t.Fatal("a Step that waited behind its cancellation committed")
			}
		}
	})
}

func TestASettlementThatWaitedCommitsAsItWasAdmitted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		id := hostStartID()
		outcome := must(NewSettlement(SettlementStatusSucceeded, must(EncodePayload(strings.Repeat("x", 8<<10)))))
		// The clock starts on a whole second, so any later time encodes longer.
		_, admitted, err := encodeAdmittedRecord(EffectSettled{ID: EffectID{Process: id.Root(), Step: 1}, Outcome: outcome, At: recordedNow()})
		if err != nil {
			t.Fatal(err)
		}
		store := newHeldStore(RecordKindSignalAdmitted)
		entered := store.entered
		runtime := kernelRuntime(t, Config{Store: store, TreeLimits: TreeLimits{MaxRecordBytes: NewQuota(uint64(len(admitted)))}})
		program := must(runtime.Build().Bind[int, int](BindingConfig{
			Definition: &boundaryDefinition{descriptor: kernelDescriptor(t, "test.boundary"), step: func(_ context.Context, turn Turn) (Transition, error) {
				if turn.Step == 1 {
					return Yield(0, []Effect{must(NewDispatcherEffect(must(EncodePayload(0)), replayNever))})
				}
				if turn.Messages.Len() < 2 {
					return Yield(0, nil)
				}
				return Complete(2, must(EncodePayload(1)))
			}},
			Dispatcher: DispatcherFunc(func(context.Context, EffectRequest, DeltaEmitter) (Settlement, error) {
				<-entered
				return outcome, nil
			}), Revision: "group",
		}))
		handle := must(runtime.Start(t.Context(), program, StartRequest[int]{ID: id}))
		synctest.Wait()
		signaled := make(chan error, 1)
		go func() {
			_, err := handle.DeliverSignals(t.Context(), must(NewSignal(SignalConfig{ID: must(ParseSignalID("hold")), Payload: must(EncodePayload(0))})))
			signaled <- err
		}()
		synctest.Wait()
		time.Sleep(time.Nanosecond)
		close(store.release)
		if err := <-signaled; err != nil {
			t.Fatal(err)
		}
		if _, err := must(handle.Await(t.Context())).Output(); err != nil {
			t.Fatal(err)
		}
	})
}
