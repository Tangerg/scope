package runtest

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Tangerg/scope/agent/run"
)

var errConformanceCrash = errors.New("runtest: simulated append acknowledgment loss")

type appendCut uint8

const (
	cutBeforeAppend appendCut = iota
	cutAfterAppend
)

func (a appendCut) String() string {
	if a == cutAfterAppend {
		return "after append"
	}
	return "before append"
}

// crashPoint loses the first batch that holds kind, either before it reaches the
// store or after, when only its acknowledgment is lost.
type crashPoint struct {
	kind run.RecordKind
	cut  appendCut
}

// startLost reports a crash that leaves no durable Process to recover.
func (c crashPoint) startLost() bool {
	return c.kind == run.RecordKindStarted && c.cut == cutBeforeAppend
}

// leavesUnknown reports a dispatch whose result never reached the log, which
// therefore cannot be known to have failed. The first Step of a
// dispatching fixture is the one that declares its Effect.
func (c crashPoint) leavesUnknown() bool {
	return c.kind == run.RecordKindStepped && c.cut == cutAfterAppend ||
		c.kind == run.RecordKindEffectSettled && c.cut == cutBeforeAppend
}

// dispatches is the number of dispatches the whole run performs: none when the
// Program needs no dispatch, or when the cut Effect is resolved instead of run.
func (c crashPoint) dispatches() int {
	if c.kind == run.RecordKindStarted || c.kind == run.RecordKindStepped && c.cut == cutAfterAppend {
		return 0
	}
	return 1
}

// appendBarrier holds the first append that matches until it is aborted, so a
// check can act while a writer still awaits its acknowledgment.
type appendBarrier struct {
	run.Store
	match    func(run.Batch) bool
	cut      appendCut
	seen     chan run.Batch
	release  chan struct{}
	selected atomic.Bool
	closed   sync.Once
}

func newAppendBarrier(store run.Store, match func(run.Batch) bool, cut appendCut) *appendBarrier {
	return &appendBarrier{Store: store, match: match, cut: cut, seen: make(chan run.Batch, 1), release: make(chan struct{})}
}

func containsRecord(kind run.RecordKind) func(run.Batch) bool {
	return func(batch run.Batch) bool { return batch.HasRecord(kind) }
}

func (a *appendBarrier) Append(ctx context.Context, batch run.Batch) error {
	if !a.match(batch) || !a.selected.CompareAndSwap(false, true) {
		return a.Store.Append(ctx, batch)
	}
	if a.cut == cutAfterAppend {
		if err := a.Store.Append(ctx, batch); err != nil {
			return err
		}
	}
	a.seen <- batch
	select {
	case <-a.release:
		return errConformanceCrash
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a *appendBarrier) abort() { a.closed.Do(func() { close(a.release) }) }

func (a *appendBarrier) await(t *testing.T) run.Batch {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), conformanceTimeout)
	defer cancel()
	select {
	case batch := <-a.seen:
		return batch
	case <-ctx.Done():
		t.Fatalf("append barrier was not reached: %v", ctx.Err())
		return run.Batch{}
	}
}

func runRecoveryConformance(t *testing.T, factory func(*testing.T) run.Store) {
	for _, kind := range []run.RecordKind{run.RecordKindStarted, run.RecordKindStepped, run.RecordKindEffectSettled, run.RecordKindExited} {
		for _, cut := range []appendCut{cutBeforeAppend, cutAfterAppend} {
			t.Run(fmt.Sprintf("crash %s %s", kind, cut), func(t *testing.T) {
				checkCrashRecovery(t, factory(t), crashPoint{kind: kind, cut: cut})
			})
		}
	}
	t.Run("same identity effects replay after their step", func(t *testing.T) { checkReplayAfterStep(t, factory(t)) })
	t.Run("committed entries survive takeover", func(t *testing.T) { checkFollowAcrossRecovery(t, factory(t)) })
	t.Run("local waits have no handshake", func(t *testing.T) { checkLocalWait(t, factory(t)) })
	t.Run("nondeterministic replay is rejected", func(t *testing.T) { checkNondeterministicReplay(t, factory(t)) })
}

// assertCommittedPrefix checks that a crash left exactly the acknowledged prefix.
func assertCommittedPrefix(t *testing.T, log run.Log, batch run.Batch, cut appendCut) {
	t.Helper()
	if cut == cutBeforeAppend && log.Head() != batch.After() {
		t.Fatalf("before-append cut advanced head: %d, want %d", log.Head(), batch.After())
	}
	if cut == cutAfterAppend && log.Head() != batch.Head() {
		t.Fatal("lost acknowledgment did not leave the exact committed batch")
	}
}

func resolveRetainedUnknown(t *testing.T, runtime *run.Runtime, recovered *run.Handle[run.Payload], root run.ProcessID) {
	t.Helper()
	awaitUnknownSettlement(t, runtime, recovered.ID())
	inspection, err := runtime.Inspect(t.Context(), recovered.ID())
	if err != nil {
		t.Fatal(err)
	}
	process, ok := inspection.Process(root)
	if !ok || len(process.PendingEffects) != 1 || process.PendingEffects[0].Outcome.Status() != run.SettlementStatusUnknown {
		t.Fatalf("unacknowledged external result did not remain unknown: %+v", process)
	}
	settlement := newSettlement(t, run.SettlementStatusSucceeded, "result")
	if err := recovered.ResolveUnknownEffect(t.Context(), process.PendingEffects[0].Request.ID(), settlement); err != nil {
		t.Fatal(err)
	}
}

func checkCrashRecovery(t *testing.T, store run.Store, crash crashPoint) {
	gate := newAppendBarrier(store, containsRecord(crash.kind), crash.cut)
	defer gate.abort()
	dispatcher := succeedingDispatcher(t)
	mode := fixtureDispatches
	if crash.kind == run.RecordKindStarted {
		mode = fixtureCompletes
	}
	program := newFixtureDefinition(t, mode).bind(t, dispatcher)
	original := newRuntime(t, run.Config{Store: gate})
	started := make(chan startResult, 1)
	input := fixtureInput(t)
	go func() {
		handle, err := original.Start(t.Context(), program, run.StartRequest[run.Payload]{ID: startID("recovery"), Input: input})
		started <- startResult{handle: handle, err: err}
	}()
	batch := gate.await(t)
	log, found, err := store.Load(t.Context(), batch.Root())
	if err != nil {
		t.Fatal(err)
	}
	if crash.startLost() {
		if found {
			t.Fatal("unacknowledged start left durable records")
		}
		gate.abort()
		if result := awaitStart(t, started); !errors.Is(result.err, errConformanceCrash) || result.handle != nil {
			t.Fatalf("failed start: %+v", result)
		}
		return
	}
	if !found {
		t.Fatal("committed prefix was lost")
	}
	if crash.kind == run.RecordKindStepped && len(dispatcher.Requests()) != 0 {
		t.Fatal("dispatcher ran before its Step was acknowledged")
	}
	assertCommittedPrefix(t, log, batch, crash.cut)
	recoverAfterCrash(t, store, program, dispatcher, batch.Root(), crash)
	gate.abort()
	awaitOriginalCrash(t, started)
}

func recoverAfterCrash(t *testing.T, store run.Store, program run.Program[run.Payload, run.Payload], dispatcher *ScriptedDispatcher, root run.ProcessID, crash crashPoint) {
	t.Helper()
	recoveredRuntime := newRuntime(t, run.Config{Store: store})
	recovered, err := recoveredRuntime.Recover(t.Context(), program, root)
	if err != nil {
		t.Fatal(err)
	}
	if crash.leavesUnknown() {
		resolveRetainedUnknown(t, recoveredRuntime, recovered, root)
	}
	result, err := recovered.Await(t.Context())
	if err != nil || result.Termination().Status() != run.StatusCompleted {
		t.Fatalf("recovered outcome=%v error=%v", result.Termination().Status(), err)
	}
	if len(dispatcher.Requests()) != crash.dispatches() {
		t.Fatalf("dispatches=%d, want %d", len(dispatcher.Requests()), crash.dispatches())
	}
}

// awaitOriginalCrash requires the superseded writer to end with the simulated
// acknowledgment loss, whether its Start or its Process observed it.
func awaitOriginalCrash(t *testing.T, started <-chan startResult) {
	t.Helper()
	start := awaitStart(t, started)
	if start.err != nil {
		if !errors.Is(start.err, errConformanceCrash) {
			t.Fatal(start.err)
		}
		return
	}
	if _, err := start.handle.Await(t.Context()); !errors.Is(err, errConformanceCrash) {
		t.Fatalf("original writer outcome=%v", err)
	}
}

func checkReplayAfterStep(t *testing.T, store run.Store) {
	gate := newAppendBarrier(store, containsRecord(run.RecordKindStepped), cutAfterAppend)
	defer gate.abort()
	dispatcher := succeedingDispatcher(t)
	definition := newFixtureDefinition(t, fixtureDispatches)
	definition.replay = run.ReplayPolicySameIdentity
	program := definition.bind(t, dispatcher)
	original := newRuntime(t, run.Config{Store: gate})
	handle := startFixture(t, original, program, "replay")
	batch := gate.await(t)
	var intended run.EffectID
	for _, entry := range batch.Entries() {
		if step, ok := entry.Record.(run.Stepped); ok {
			for intent := range step.Intents() {
				intended = intent.ID
			}
		}
	}
	if !intended.Valid() || len(dispatcher.Requests()) != 0 {
		t.Fatal("step cut did not precede dispatch")
	}
	recoveredRuntime := newRuntime(t, run.Config{Store: store})
	recovered, err := recoveredRuntime.Recover(t.Context(), program, handle.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := recovered.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	requests := dispatcher.Requests()
	if len(requests) != 1 || requests[0].ID() != intended {
		t.Fatalf("replay identity changed: %v", requests)
	}
	gate.abort()
	if _, err := handle.Await(t.Context()); !errors.Is(err, errConformanceCrash) {
		t.Fatal(err)
	}
}

func checkFollowAcrossRecovery(t *testing.T, store run.Store) {
	program := newFixtureDefinition(t, fixtureWaits).bind(t, nil)
	original := newRuntime(t, run.Config{Store: store})
	handle := startFixture(t, original, program, "follow")
	awaitOpenWait(t, original, handle.ID())
	before := loadStoreLog(t, store, handle.ID())
	prefix := collectFollowed(t, original, handle.ID(), 0, before.Head())
	assertStoreEntries(t, prefix, before.Entries)
	if closeErr := original.Close(t.Context()); closeErr != nil {
		t.Fatal(closeErr)
	}
	recoveredRuntime := newRuntime(t, run.Config{Store: store})
	recovered, err := recoveredRuntime.Recover(t.Context(), program, handle.ID())
	if err != nil {
		t.Fatal(err)
	}
	if err := recovered.Answer(t.Context(), fixtureWaitKey(t), "answer"); err != nil {
		t.Fatal(err)
	}
	if _, err := recovered.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	after := loadStoreLog(t, store, handle.ID())
	suffix := collectFollowed(t, recoveredRuntime, recovered.ID(), before.Head(), after.Head())
	assertStoreEntries(t, suffix, after.Entries[len(before.Entries):])
}

func checkLocalWait(t *testing.T, store run.Store) {
	program := newFixtureDefinition(t, fixtureWaits).bind(t, nil)
	runtime := newRuntime(t, run.Config{Store: store})
	handle := startFixture(t, runtime, program, "wait")
	awaitOpenWait(t, runtime, handle.ID())
	if answerErr := handle.Answer(t.Context(), fixtureWaitKey(t), "answer"); answerErr != nil {
		t.Fatal(answerErr)
	}
	result, err := handle.Await(t.Context())
	if err != nil || result.Termination().Status() != run.StatusCompleted {
		t.Fatalf("wait result=%v error=%v", result.Termination().Status(), err)
	}
	log := loadStoreLog(t, store, handle.ID())
	steps := 0
	for _, entry := range log.Entries {
		if record, ok := entry.Record.(run.Stepped); ok {
			if record.Transition.EffectCount() != 0 {
				t.Fatal("local wait manufactured an effect")
			}
			steps++
			if record.Step == 1 && record.Delivered != 0 || record.Step == 2 && record.Delivered != 1 {
				t.Fatalf("wait inbox had handshake messages: %+v", record)
			}
		}
	}
	if steps != 2 {
		t.Fatalf("wait required %d steps, want exactly opening and answer", steps)
	}
}

func checkNondeterministicReplay(t *testing.T, store run.Store) {
	program := newFixtureDefinition(t, fixtureDiverges).bind(t, nil)
	runtime := newRuntime(t, run.Config{Store: store})
	handle := startFixture(t, runtime, program, "unstable")
	if _, err := handle.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	recoveredRuntime := newRuntime(t, run.Config{Store: store})
	if _, err := recoveredRuntime.Recover(t.Context(), program, handle.ID()); !errors.Is(err, run.ErrNondeterministicStep) {
		t.Fatalf("nondeterministic replay=%v", err)
	}
}

func awaitUnknownSettlement(t *testing.T, runtime *run.Runtime, root run.ProcessID) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), conformanceTimeout)
	defer cancel()
	for entry, err := range runtime.Follow(ctx, root, 0) {
		if err != nil {
			t.Fatal(err)
		}
		settled, ok := entry.Record.(run.EffectSettled)
		if ok && settled.ID.Process == root && settled.Outcome.Status() == run.SettlementStatusUnknown {
			return
		}
	}
	t.Fatal("unacknowledged effect did not receive a durable unknown outcome")
}

func collectFollowed(t *testing.T, runtime *run.Runtime, root run.ProcessID, after, through run.LSN) []run.Entry {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), conformanceTimeout)
	defer cancel()
	var entries []run.Entry
	for entry, err := range runtime.Follow(ctx, root, after) {
		if err != nil {
			t.Fatal(err)
		}
		entries = append(entries, entry)
		if entry.LSN == through {
			break
		}
	}
	return entries
}

func awaitOpenWait(t *testing.T, runtime *run.Runtime, root run.ProcessID) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), conformanceTimeout)
	defer cancel()
	for entry, err := range runtime.Follow(ctx, root, 0) {
		if err != nil {
			t.Fatal(err)
		}
		if step, ok := entry.Record.(run.Stepped); ok && step.Process == root && len(step.Transition.Waits()) == 1 {
			return
		}
	}
	t.Fatal("no committed local wait was observed")
}

type startResult struct {
	handle *run.Handle[run.Payload]
	err    error
}

func awaitStart(t *testing.T, started <-chan startResult) startResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), conformanceTimeout)
	defer cancel()
	select {
	case result := <-started:
		return result
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		return startResult{}
	}
}
