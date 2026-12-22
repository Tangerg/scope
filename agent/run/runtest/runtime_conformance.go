package runtest

import (
	"context"
	"errors"
	"iter"
	"strings"
	"testing"

	"github.com/Tangerg/scope/agent/run"
)

func runRuntimeConformance(t *testing.T, factory func(*testing.T) run.Store) {
	t.Run("start retries do not activate another writer", func(t *testing.T) { checkStartRetry(t, factory(t)) })
	t.Run("signal receipts survive recovery", func(t *testing.T) { checkSignalReceiptRecovery(t, factory(t)) })
	t.Run("closing joins in-flight root admissions", func(t *testing.T) { checkCloseDuringStart(t, factory(t)) })
	t.Run("initial record respects its declared byte bound", func(t *testing.T) { checkInitialRecordLimit(t, factory(t)) })
	t.Run("loads cannot substitute another root", func(t *testing.T) { checkLoadRootIsolation(t, factory(t)) })
	t.Run("canceling uncertainty exits with the outcome still unknown", func(t *testing.T) { checkUnresolvedCancellation(t, factory(t)) })
	t.Run("checkpoint recovery keeps the same local wait", func(t *testing.T) { checkCheckpointWait(t, factory(t)) })
}

func checkStartRetry(t *testing.T, store run.Store) {
	program := newFixtureDefinition(t, fixtureWaits).bind(t, nil)
	original := newRuntime(t, run.Config{Store: store})
	request := run.StartRequest[run.Payload]{ID: startID("start-retry"), Input: fixtureInput(t)}
	first, err := original.Start(t.Context(), program, request)
	if err != nil {
		t.Fatal(err)
	}
	awaitOpenWait(t, original, first.ID())
	before := loadStoreLog(t, store, first.ID())
	replacement := newRuntime(t, run.Config{Store: store})
	retry, err := replacement.Start(t.Context(), program, request)
	if err != nil {
		t.Fatal(err)
	}
	if retry.ID() != first.ID() || retry.Epoch() != first.Epoch() {
		t.Fatal("retry changed the root or its writer epoch")
	}
	after := loadStoreLog(t, store, first.ID())
	assertStoreEntries(t, after.Entries, before.Entries)
	request.Input = encodePayload(t, "another input")
	var conflict *run.StartConflictError
	if _, startErr := replacement.Start(t.Context(), program, request); !errors.As(startErr, &conflict) {
		t.Fatalf("conflicting start result=%v", startErr)
	}
	if answerErr := first.Answer(t.Context(), fixtureWaitKey(t), "answer"); answerErr != nil {
		t.Fatal(answerErr)
	}
	result, err := retry.Await(t.Context())
	if err != nil || result.Termination().Status() != run.StatusCompleted {
		t.Fatalf("retry observation status=%s error=%v", result.Termination().Status(), err)
	}
}

func checkSignalReceiptRecovery(t *testing.T, store run.Store) {
	program := newFixtureDefinition(t, fixtureWaits).bind(t, nil)
	original := newRuntime(t, run.Config{Store: store})
	handle := startFixture(t, original, program, "signal-retry")
	awaitOpenWait(t, original, handle.ID())
	if pauseErr := handle.Pause(t.Context(), "hold the answer for recovery"); pauseErr != nil {
		t.Fatal(pauseErr)
	}
	signalID, err := run.ParseSignalID("one-answer")
	if err != nil {
		t.Fatal(err)
	}
	signal, err := run.NewSignal(run.SignalConfig{ID: signalID, Wait: fixtureWaitKey(t), Payload: encodePayload(t, "answer")})
	if err != nil {
		t.Fatal(err)
	}
	if accepted, signalErr := handle.DeliverSignals(t.Context(), signal); signalErr != nil || !accepted {
		t.Fatalf("first signal accepted=%t error=%v", accepted, signalErr)
	}
	before := loadStoreLog(t, store, handle.ID())
	if accepted, signalErr := handle.DeliverSignals(t.Context(), signal); signalErr != nil || accepted {
		t.Fatalf("duplicate signal accepted=%t error=%v", accepted, signalErr)
	}
	conflict, err := run.NewSignal(run.SignalConfig{ID: signalID, Wait: signal.Wait(), Payload: encodePayload(t, "conflicting answer")})
	if err != nil {
		t.Fatal(err)
	}
	if _, signalErr := handle.DeliverSignals(t.Context(), conflict); !errors.Is(signalErr, run.ErrSignalConflict) {
		t.Fatalf("conflicting signal=%v", signalErr)
	}
	if _, signalErr := handle.DeliverSignals(t.Context(), signal, run.Signal{}); !errors.Is(signalErr, run.ErrInvalidMessage) {
		t.Fatalf("partially invalid signal batch=%v", signalErr)
	}
	assertStoreEntries(t, loadStoreLog(t, store, handle.ID()).Entries, before.Entries)
	if closeErr := original.Close(t.Context()); closeErr != nil {
		t.Fatal(closeErr)
	}
	replacement := newRuntime(t, run.Config{Store: store})
	restored, err := replacement.Recover(t.Context(), program, handle.ID())
	if err != nil {
		t.Fatal(err)
	}
	if accepted, signalErr := restored.DeliverSignals(t.Context(), signal); signalErr != nil || accepted {
		t.Fatalf("recovered signal retry accepted=%t error=%v", accepted, signalErr)
	}
	if resumeErr := restored.Resume(t.Context()); resumeErr != nil {
		t.Fatal(resumeErr)
	}
	result, err := restored.Await(t.Context())
	if err != nil || result.Termination().Status() != run.StatusCompleted {
		t.Fatalf("recovered answer status=%s error=%v", result.Termination().Status(), err)
	}
	if result.Usage().AcceptedMessages != 1 {
		t.Fatalf("one answer counted as %d messages", result.Usage().AcceptedMessages)
	}
}

func checkCloseDuringStart(t *testing.T, store run.Store) {
	entered, returned, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	admitter := run.ProcessAdmitterFunc(func(ctx context.Context, _ run.ProcessAdmission) error {
		close(entered)
		defer close(returned)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-release:
			return nil
		}
	})
	runtime := newRuntime(t, run.Config{Store: store, ProcessAdmitter: admitter})
	program := newFixtureDefinition(t, fixtureCompletes).bind(t, nil)
	id := startID("close-start")
	input := fixtureInput(t)
	started := make(chan error, 1)
	go func() {
		_, startErr := runtime.Start(t.Context(), program, run.StartRequest[run.Payload]{ID: id, Input: input})
		started <- startErr
	}()
	ctx, cancel := context.WithTimeout(t.Context(), conformanceTimeout)
	defer cancel()
	select {
	case <-entered:
	case <-ctx.Done():
		close(release)
		t.Fatal("root admission was never called")
	}
	closeErr := runtime.Close(ctx)
	select {
	case <-returned:
	default:
		t.Error("Runtime.Close returned before its root admission stopped")
	}
	close(release)
	if closeErr != nil {
		t.Fatal(closeErr)
	}
	select {
	case startErr := <-started:
		if startErr == nil {
			t.Fatal("closed runtime acknowledged a new root")
		}
	case <-ctx.Done():
		t.Fatal("closed runtime left Start running")
	}
	if _, found, loadErr := store.Load(t.Context(), id.Root()); loadErr != nil || found {
		t.Fatalf("closed runtime appended after Close: found=%t error=%v", found, loadErr)
	}
}

func checkInitialRecordLimit(t *testing.T, store run.Store) {
	const recordLimit = 1024
	runtime := newRuntime(t, run.Config{Store: store, TreeLimits: run.TreeLimits{MaxRecordBytes: run.NewQuota(recordLimit)}})
	program := newFixtureDefinition(t, fixtureCompletes).bind(t, nil)
	id := startID("oversized-start")
	if _, startErr := runtime.Start(t.Context(), program, run.StartRequest[run.Payload]{ID: id, Input: encodePayload(t, strings.Repeat("x", recordLimit*2))}); !errors.Is(startErr, run.ErrResourceLimitExceeded) {
		t.Fatalf("oversized initial record=%v", startErr)
	}
	if _, found, loadErr := store.Load(t.Context(), id.Root()); loadErr != nil || found {
		t.Fatalf("oversized start committed a log: found=%t error=%v", found, loadErr)
	}
}

func checkLoadRootIsolation(t *testing.T, store run.Store) {
	program := newFixtureDefinition(t, fixtureCompletes).bind(t, nil)
	original := newRuntime(t, run.Config{Store: store})
	first := startFixture(t, original, program, "first-root")
	if _, awaitErr := first.Await(t.Context()); awaitErr != nil {
		t.Fatal(awaitErr)
	}
	before := loadStoreLog(t, store, first.ID())
	replacement := newRuntime(t, run.Config{Store: redirectedStore{Store: store, target: first.ID()}})
	other := startID("other-root")
	if _, startErr := replacement.Start(t.Context(), program, run.StartRequest[run.Payload]{ID: other, Input: fixtureInput(t)}); !errors.Is(startErr, run.ErrInvalidLog) {
		t.Fatalf("Start accepted a substituted root: %v", startErr)
	}
	if _, recoverErr := replacement.Recover(t.Context(), program, other.Root()); !errors.Is(recoverErr, run.ErrInvalidLog) {
		t.Fatalf("Recover accepted a substituted root: %v", recoverErr)
	}
	assertStoreEntries(t, loadStoreLog(t, store, first.ID()).Entries, before.Entries)
}

// redirectedStore reads the target's log whatever root it is asked for.
type redirectedStore struct {
	run.Store
	target run.ProcessID
}

func (r redirectedStore) Load(ctx context.Context, _ run.ProcessID) (run.Log, bool, error) {
	return r.Store.Load(ctx, r.target)
}

func (r redirectedStore) Read(ctx context.Context, _ run.ProcessID, after run.LSN) iter.Seq2[run.Entry, error] {
	return r.Store.Read(ctx, r.target, after)
}

func checkUnresolvedCancellation(t *testing.T, store run.Store) {
	dispatcher, err := NewScriptedDispatcher(ScriptedDispatcherConfig{Calls: []ScriptedCall{{Settlement: newSettlement(t, run.SettlementStatusUnknown, nil)}}})
	if err != nil {
		t.Fatal(err)
	}
	program := newFixtureDefinition(t, fixtureDispatches).bind(t, dispatcher)
	runtime := newRuntime(t, run.Config{Store: store})
	handle := startFixture(t, runtime, program, "cancel-unknown")
	awaitUnknownSettlement(t, runtime, handle.ID())
	if cancelErr := handle.Cancel(t.Context(), run.Cancellation{Target: handle.ID(), Reason: "stop with the external outcome unknown"}); cancelErr != nil {
		t.Fatal(cancelErr)
	}
	result, err := handle.Await(t.Context())
	if err != nil || result.Termination().Status() != run.StatusCanceled || len(dispatcher.Requests()) != 1 {
		t.Fatalf("cancellation status=%s calls=%d error=%v", result.Termination().Status(), len(dispatcher.Requests()), err)
	}
	requireUnknownBeforeExit(t, loadStoreLog(t, store, handle.ID()))
	inspection, err := runtime.Inspect(t.Context(), handle.ID())
	if err != nil {
		t.Fatal(err)
	}
	process, found := inspection.Process(handle.ID())
	if !found || len(process.PendingEffects) != 1 || process.PendingEffects[0].Outcome.Status() != run.SettlementStatusUnknown {
		t.Fatal("cancellation discarded the unknown effect")
	}
}

func requireUnknownBeforeExit(t *testing.T, log run.Log) {
	t.Helper()
	var unknownAt, exitedAt run.LSN
	for _, entry := range log.Entries {
		switch record := entry.Record.(type) {
		case run.EffectSettled:
			if record.Outcome.Status() != run.SettlementStatusUnknown {
				t.Fatal("cancellation invented a definite outcome")
			}
			unknownAt = entry.LSN
		case run.Exited:
			exitedAt = entry.LSN
		}
	}
	if unknownAt == 0 || exitedAt <= unknownAt {
		t.Fatal("canceled Exit did not follow the unknown outcome")
	}
}

func checkCheckpointWait(t *testing.T, store run.Store) {
	gate := newAppendBarrier(store, containsRecord(run.RecordKindCheckpoint), cutAfterAppend)
	defer gate.abort()
	program := newFixtureDefinition(t, fixtureWaits).bind(t, nil)
	original := newRuntime(t, run.Config{Store: gate, CheckpointInterval: 1})
	handle := startFixture(t, original, program, "checkpoint-wait")
	gate.await(t)
	if _, found := loadStoreLog(t, store, handle.ID()).Entries[0].Record.(run.Checkpoint); !found {
		t.Fatal("checkpoint barrier did not commit its recovery segment")
	}
	replacement := newRuntime(t, run.Config{Store: store})
	restored, err := replacement.Recover(t.Context(), program, handle.ID())
	if err != nil {
		t.Fatal(err)
	}
	inspection, err := replacement.Inspect(t.Context(), restored.ID())
	if err != nil {
		t.Fatal(err)
	}
	process, found := inspection.Process(handle.ID())
	if !found || len(process.Waits) != 1 || process.Waits[0].Key != fixtureWaitKey(t) {
		t.Fatal("checkpoint recovery changed the unanswered local wait")
	}
	if answerErr := restored.Answer(t.Context(), process.Waits[0].Key, "answer"); answerErr != nil {
		t.Fatal(answerErr)
	}
	if _, awaitErr := restored.Await(t.Context()); awaitErr != nil {
		t.Fatal(awaitErr)
	}
	gate.abort()
	if _, awaitErr := handle.Await(t.Context()); !errors.Is(awaitErr, errConformanceCrash) {
		t.Fatalf("original checkpoint writer result=%v", awaitErr)
	}
}
