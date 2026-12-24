package run

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"reflect"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func TestObservationFollowsTakeoverWhileOldWriterIsIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := NewMemoryStore()
		original := kernelRuntime(t, Config{Store: store})
		program := lifecycleEchoProgram(t, original, "test.observation_takeover")
		ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
		defer cancel()
		handle := must(original.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
		waitForKernelStep(t, ctx, handle, 1)
		head := must(original.Inspect(ctx, handle.ID())).Head
		observed := make(chan error, 1)
		go func() {
			cursor, exited := head, false
			for entry, err := range original.Follow(ctx, handle.ID(), head) {
				if err != nil {
					observed <- err
					return
				}
				if entry.LSN != cursor+1 {
					observed <- ErrInvalidLog
					return
				}
				cursor = entry.LSN
				if record, ok := entry.Record.(Exited); ok && record.Process == handle.ID() {
					exited = true
				}
			}
			if !exited {
				observed <- errors.New("observation ended without the committed root exit")
				return
			}
			observed <- nil
		}()
		synctest.Wait()
		replacement := kernelRuntime(t, Config{Store: store})
		recovered := must(replacement.Recover(ctx, program, handle.ID()))
		if err := recovered.Answer(ctx, kernelWait().Key.ID(recovered.ID()), 42); err != nil {
			t.Fatal(err)
		}
		if _, err := recovered.Await(ctx); err != nil {
			t.Fatal(err)
		}
		if err := <-observed; err != nil {
			t.Fatalf("old handle missed the replacement writer's commits: %v", err)
		}
	})
}

func TestTerminalRecoveryObservationsStopAtCommittedHead(t *testing.T) {
	for _, test := range []struct {
		name     string
		interval uint64
	}{
		{"replayed prefix", 0},
		{"checkpoint prefix", 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := NewMemoryStore()
			original := kernelRuntime(t, Config{Store: store, CheckpointInterval: test.interval})
			program := treeFixtureProgram(t, original, 0, false, false, Budget{})
			ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
			defer cancel()
			handle := must(original.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
			if _, err := handle.Await(ctx); err != nil {
				t.Fatal(err)
			}
			if err := original.Close(ctx); err != nil {
				t.Fatal(err)
			}
			exited := must(original.Inspect(ctx, handle.ID())).Head
			replacement := kernelRuntime(t, Config{Store: store})
			recovered := must(replacement.Recover(ctx, program, handle.ID()))
			view := must(replacement.Inspect(ctx, recovered.ID()))
			if view.Head != exited+1 || view.Epoch != 2 {
				t.Fatal("recovery did not commit a new writer epoch")
			}
			head := view.Head
			for _, after := range []LSN{0, exited, head} {
				cursor := after
				for entry, err := range replacement.Follow(ctx, recovered.ID(), after) {
					if err != nil || entry.LSN != cursor+1 {
						t.Fatalf("observation after %d: entry=%+v error=%v", after, entry, err)
					}
					cursor = entry.LSN
				}
				if cursor != head {
					t.Fatalf("observation after %d stopped at %d, want %d", after, cursor, head)
				}
			}
		})
	}
}

func TestTerminalObservationFencesRecoveryAtFirstPull(t *testing.T) {
	for _, test := range []struct {
		name       string
		beforePull bool
		beforeRead bool
	}{
		{"recovery before first pull", true, false},
		{"recovery before history snapshot", false, true},
		{"recovery during delivery", false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			memory := NewMemoryStore()
			store := &publicObservationStore{store: memory}
			original := kernelRuntime(t, Config{Store: store})
			program := treeFixtureProgram(t, original, 0, false, false, Budget{})
			ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
			defer cancel()
			handle := must(original.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
			if _, err := handle.Await(ctx); err != nil {
				t.Fatal(err)
			}
			if err := original.Close(ctx); err != nil {
				t.Fatal(err)
			}
			head := must(original.Inspect(ctx, handle.ID())).Head
			replacement := kernelRuntime(t, Config{Store: store})
			var recoveredHead LSN
			recoverOnce := func() {
				if recoveredHead == 0 {
					recovered := must(replacement.Recover(ctx, program, handle.ID()))
					recoveredHead = must(replacement.Inspect(ctx, recovered.ID())).Head
				}
			}
			observations := original.Follow(ctx, handle.ID(), 0)
			if test.beforePull {
				recoverOnce()
				head = recoveredHead
			}
			if test.beforeRead {
				store.read = func(readContext context.Context, root ProcessID, after LSN) iter.Seq2[Entry, error] {
					recoverOnce()
					return func(yield func(Entry, error) bool) {
						for entry, err := range memory.Read(readContext, root, after) {
							if entry.LSN > head {
								yield(Entry{}, errors.New("later epoch unavailable"))
								return
							}
							if !yield(entry, err) {
								return
							}
						}
					}
				}
			}
			var cursor LSN
			for entry, err := range observations {
				if err != nil || entry.LSN != cursor+1 {
					t.Fatalf("observation entry=%+v error=%v", entry, err)
				}
				cursor = entry.LSN
				recoverOnce()
			}
			if recoveredHead == 0 || cursor != head {
				t.Fatalf("observation ended at %d, want fixed head %d; recovered head=%d", cursor, head, recoveredHead)
			}
		})
	}
}

func TestActiveObservationDeliversTheWholeTerminalSnapshot(t *testing.T) {
	memory := NewMemoryStore()
	store := &publicObservationStore{store: memory}
	original := kernelRuntime(t, Config{Store: store})
	program := lifecycleEchoProgram(t, original, "test.observation")
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	handle := must(original.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
	waitForKernelStep(t, ctx, handle, 1)
	replacement := kernelRuntime(t, Config{Store: store})
	var head LSN
	store.read = func(readContext context.Context, root ProcessID, after LSN) iter.Seq2[Entry, error] {
		if head == 0 {
			if err := handle.Answer(ctx, kernelWait().Key.ID(handle.ID()), 42); err != nil {
				t.Fatal(err)
			}
			if _, err := handle.Await(ctx); err != nil {
				t.Fatal(err)
			}
			if err := original.Close(ctx); err != nil {
				t.Fatal(err)
			}
			recovered := must(replacement.Recover(ctx, program, handle.ID()))
			head = must(replacement.Inspect(ctx, recovered.ID())).Head
		}
		return memory.Read(readContext, root, after)
	}
	var cursor LSN
	for entry, err := range original.Follow(ctx, handle.ID(), 0) {
		if err != nil || entry.LSN != cursor+1 {
			t.Fatalf("active observation entry=%+v error=%v", entry, err)
		}
		cursor = entry.LSN
	}
	if cursor != head {
		t.Fatalf("terminal snapshot ended at %d, want %d", cursor, head)
	}
}

func TestTerminalObservationRejectsHistoryShorterThanItsConfirmedHead(t *testing.T) {
	store := &publicObservationStore{store: NewMemoryStore()}
	runtime := kernelRuntime(t, Config{Store: store})
	program := treeFixtureProgram(t, runtime, 0, false, false, Budget{})
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	handle := must(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
	if _, err := handle.Await(ctx); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Close(ctx); err != nil {
		t.Fatal(err)
	}
	log := must(runtime.History(ctx, handle.ID()))
	for _, entries := range [][]Entry{nil, log.Entries[:len(log.Entries)-1]} {
		store.read = func(context.Context, ProcessID, LSN) iter.Seq2[Entry, error] {
			return func(yield func(Entry, error) bool) {
				for _, entry := range entries {
					if !yield(entry, nil) {
						return
					}
				}
			}
		}
		failures := 0
		for entry, err := range runtime.Follow(ctx, handle.ID(), 0) {
			if entry.Record != nil || !errors.Is(err, ErrInvalidLog) {
				t.Fatalf("truncated history published entry=%+v error=%v", entry, err)
			}
			failures++
		}
		if failures != 1 {
			t.Fatalf("truncated history reported %d failures, want one", failures)
		}
	}
}

func TestObservationCancellationStopsBufferedDelivery(t *testing.T) {
	runtime := kernelRuntime(t, Config{})
	program := treeFixtureProgram(t, runtime, 0, false, false, Budget{})
	handle := must(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
	if _, err := handle.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	entries, failures := 0, 0
	for entry, err := range runtime.Follow(ctx, handle.ID(), 0) {
		if err != nil {
			if !errors.Is(err, context.Canceled) || entry.Record != nil {
				t.Fatalf("cancellation returned entry=%+v error=%v", entry, err)
			}
			failures++
			continue
		}
		entries++
		if entries != 1 {
			t.Fatalf("canceled observation still delivered buffered record %d", entry.LSN)
		}
		cancel()
	}
	if entries != 1 || failures != 1 {
		t.Fatalf("canceled observation returned entries=%d failures=%d", entries, failures)
	}
}

func TestObservationCancellationAtAnEmptyTailDoesNotStopTheWriter(t *testing.T) {
	for _, test := range []struct {
		name  string
		local bool
	}{
		{"local commit notification", true},
		{"another runtime's writer", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				memory := NewMemoryStore()
				store := &publicObservationStore{store: memory}
				writer := kernelRuntime(t, Config{Store: store})
				program := lifecycleEchoProgram(t, writer, "test.observation_cancel")
				request := StartRequest[int]{ID: hostStartID()}
				owned := must(writer.Start(t.Context(), program, request))
				waitForKernelStep(t, t.Context(), owned, 1)
				reader := writer
				if !test.local {
					reader = kernelRuntime(t, Config{Store: store})
				}
				head := must(writer.Inspect(t.Context(), owned.ID())).Head
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				store.read = func(readContext context.Context, root ProcessID, after LSN) iter.Seq2[Entry, error] {
					return func(yield func(Entry, error) bool) {
						for entry, err := range memory.Read(readContext, root, after) {
							if !yield(entry, err) {
								return
							}
						}
						cancel()
					}
				}
				failures := 0
				for entry, err := range reader.Follow(ctx, owned.ID(), head) {
					if entry.Record != nil || entry.LSN != 0 || !errors.Is(err, context.Canceled) {
						t.Fatalf("empty-tail cancellation returned entry=%+v error=%v", entry, err)
					}
					failures++
				}
				if failures != 1 {
					t.Fatalf("empty-tail cancellation reported %d failures, want one", failures)
				}
				store.read = nil
				if current := must(writer.Inspect(t.Context(), owned.ID())); current.Head != head {
					t.Fatal("canceling observation changed committed progress")
				}
				if err := owned.Answer(t.Context(), kernelWait().Key.ID(owned.ID()), 42); err != nil {
					t.Fatal(err)
				}
				result := must(owned.Await(t.Context()))
				if output, err := result.Output(); err != nil || output != 42 {
					t.Fatalf("observation cancellation stopped the writer: output=%d error=%v", output, err)
				}
			})
		})
	}
}

func TestObservationPropagatesHistoryFailureAfterConfirmingHead(t *testing.T) {
	store := &publicObservationStore{store: NewMemoryStore()}
	runtime := kernelRuntime(t, Config{Store: store})
	program := treeFixtureProgram(t, runtime, 0, false, false, Budget{})
	handle := must(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
	if _, err := handle.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	head := must(runtime.Inspect(t.Context(), handle.ID())).Head
	cause := errors.New("committed history is unavailable")
	store.read = func(context.Context, ProcessID, LSN) iter.Seq2[Entry, error] {
		return func(yield func(Entry, error) bool) { yield(Entry{}, cause) }
	}
	failures := 0
	for entry, err := range runtime.Follow(t.Context(), handle.ID(), 0) {
		if entry.Record != nil || entry.LSN != 0 || !errors.Is(err, cause) {
			t.Fatalf("history failure returned entry=%+v error=%v", entry, err)
		}
		failures++
	}
	if failures != 1 {
		t.Fatalf("history failure reported %d times, want once", failures)
	}
	store.read = nil
	var cursor LSN
	for entry, err := range runtime.Follow(t.Context(), handle.ID(), 0) {
		if err != nil {
			t.Fatal(err)
		}
		cursor = entry.LSN
	}
	if cursor != head {
		t.Fatal("a failed read changed a subsequent observation")
	}
}

func TestAnotherRuntimeAwaitsTheCommittedExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		memory := NewMemoryStore()
		store := &publicObservationStore{store: memory}
		writer := kernelRuntime(t, Config{Store: store})
		program := lifecycleEchoProgram(t, writer, "test.remote_await")
		request := StartRequest[int]{ID: hostStartID()}
		owned := must(writer.Start(t.Context(), program, request))
		waitForKernelStep(t, t.Context(), owned, 1)
		reader := kernelRuntime(t, Config{Store: store})
		observer := must(reader.Start(t.Context(), program, request))
		polled := make(chan struct{})
		reads := 0
		store.read = func(ctx context.Context, root ProcessID, after LSN) iter.Seq2[Entry, error] {
			reads++
			if reads == 2 {
				close(polled)
			}
			return memory.Read(ctx, root, after)
		}
		type outcome struct {
			result Result[int]
			err    error
		}
		completed := make(chan outcome, 1)
		go func() {
			result, err := observer.Await(t.Context())
			completed <- outcome{result: result, err: err}
		}()
		<-polled
		if err := owned.Answer(t.Context(), kernelWait().Key.ID(owned.ID()), 42); err != nil {
			t.Fatal(err)
		}
		observed := <-completed
		if observed.err != nil {
			t.Fatal(observed.err)
		}
		if output, err := observed.result.Output(); err != nil || output != 42 {
			t.Fatalf("remote wait lost the committed result: output=%d error=%v", output, err)
		}
		committed := must(owned.Await(t.Context()))
		if observed.result.ProcessID() != committed.ProcessID() || !observed.result.FinishedAt().Equal(committed.FinishedAt()) || observed.result.Usage() != committed.Usage() {
			t.Fatal("remote wait projected a different terminal outcome")
		}
	})
}

func TestLogWalkProjectsConsumedAnswersFromStartAndCheckpoint(t *testing.T) {
	runtime := kernelRuntime(t, Config{Store: NewMemoryStore(), CheckpointInterval: 1})
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	program := lifecycleEchoProgram(t, runtime, "test.walk_answers")
	handle := must(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
	var cut LSN
	for entry, err := range runtime.Follow(ctx, handle.ID(), 0) {
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := entry.Record.(Checkpoint); ok {
			cut = entry.LSN
			break
		}
	}
	answer := must(EncodePayload(42))
	if err := handle.Answer(ctx, kernelWait().Key.ID(handle.ID()), 42); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Await(ctx); err != nil {
		t.Fatal(err)
	}
	history := must(runtime.History(ctx, handle.ID()))
	if cut == 0 {
		t.Fatal("waiting process produced no checkpoint")
	}
	for _, log := range []Log{history, {Root: history.Root, Entries: history.Entries[cut-1:]}} {
		next := log.Entries[0].LSN
		answers := 0
		view, err := log.Walk(func(entry Entry, consumed Inbox) error {
			if entry.LSN != next {
				t.Fatalf("visited position %d, want %d", entry.LSN, next)
			}
			next++
			if step, ok := entry.Record.(Stepped); ok {
				if len(consumed.Messages()) != step.Messages {
					t.Fatal("walk lost a consumed answer")
				}
			} else if !consumed.empty() {
				t.Fatal("a non-Step claimed an input")
			}
			for _, message := range consumed.Messages() {
				signal, ok := message.(Signal)
				if !ok || signal.Wait() != kernelWait().Key || !signal.Payload().Equal(answer) {
					t.Fatalf("unexpected consumed message: %#v", message)
				}
				answers++
			}
			return nil
		})
		if err != nil || view.ID != history.Root || !view.Termination.Valid() || next != history.Head()+1 || answers != 1 {
			t.Fatalf("walk ended at %d with %d answers: %v", next-1, answers, err)
		}
		stop := errors.New("stop after first record")
		visits := 0
		view, err = log.Walk(func(Entry, Inbox) error { visits++; return stop })
		if !errors.Is(err, stop) || visits != 1 || view.ID.Valid() {
			t.Fatalf("walk continued after visitor error: visits=%d error=%v", visits, err)
		}
	}
}

func TestWatchProjectsEachCommittedSnapshotOnceAcrossWriters(t *testing.T) {
	store := NewMemoryStore()
	writer := kernelRuntime(t, Config{Store: store, CheckpointInterval: 1})
	program := lifecycleEchoProgram(t, writer, "test.watch")
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	root := must(writer.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
	waitForKernelStep(t, ctx, root, 1)
	loads := 0
	source := &publicObservationStore{store: store, load: func(ctx context.Context, id ProcessID) (Log, bool, error) {
		loads++
		return store.Load(ctx, id)
	}}
	reader := kernelRuntime(t, Config{Store: source})
	next, stop := iter.Pull2(reader.Watch(ctx, root.ID()))
	defer stop()
	pull := func() TreeInspection {
		t.Helper()
		head, err, ok := next()
		if err != nil || !ok {
			t.Fatalf("watch ended before the expected snapshot: ok=%t error=%v", ok, err)
		}
		return head
	}
	first := pull()
	wait := first.Processes[0].Waits[0].Key
	first.Processes[0].Waits[0] = Wait{}
	if err := writer.Close(ctx); err != nil {
		t.Fatal(err)
	}
	replacement := kernelRuntime(t, Config{Store: store, CheckpointInterval: 1})
	recovered := must(replacement.Recover(ctx, program, root.ID()))
	for range 10 {
		if err := recovered.Pause(ctx, "accumulate committed records"); err != nil {
			t.Fatal(err)
		}
		if err := recovered.Resume(ctx); err != nil {
			t.Fatal(err)
		}
	}
	second := pull()
	if second.Epoch != 2 || second.Head < first.Head+21 || len(second.Processes[0].Waits) != 1 || second.Processes[0].Waits[0].Key != wait {
		t.Fatalf("watch published a partial or aliased snapshot: %+v", second)
	}
	if err := recovered.Answer(ctx, wait.ID(recovered.ID()), 42); err != nil {
		t.Fatal(err)
	}
	_, err := recovered.Await(ctx)
	if err != nil {
		t.Fatal(err)
	}
	last := pull()
	output, ok := last.Processes[0].Termination.Output()
	if !ok || must(output.Decode[int]()) != 42 || last.Head <= second.Head {
		t.Fatalf("lost terminal result: %+v", last)
	}
	if _, err, ok := next(); ok || err != nil || loads != 1 {
		t.Fatalf("terminal stream: next=%t error=%v recovery loads=%d", ok, err, loads)
	}
}

func TestWatchRejectsAnInvalidTailWithoutPublishingItsPrefix(t *testing.T) {
	base := publicBoundaryLog(t, false)
	pause := ControlRequested{Process: base.Root, Kind: ControlKindPause, Reason: "pause between snapshots", At: recordedNow()}
	extended := integrityAppend(base, pause, newActivation())
	if err := extended.Validate(); err != nil {
		t.Fatalf("invalid history before changing the epoch: %v", err)
	}
	bad := extended.Entries[len(extended.Entries)-1]
	bad.Epoch++
	if err := bad.ValidateFor(base.Root); err != nil {
		t.Fatalf("fixture must be a valid entry in the wrong epoch: %v", err)
	}
	store := &publicObservationStore{
		load: func(context.Context, ProcessID) (Log, bool, error) { return base, true, nil },
		read: func(context.Context, ProcessID, LSN) iter.Seq2[Entry, error] {
			return func(yield func(Entry, error) bool) {
				if yield(extended.Entries[len(base.Entries)], nil) {
					yield(bad, nil)
				}
			}
		},
	}
	reader := kernelRuntime(t, Config{Store: store})
	next, stop := iter.Pull2(reader.Watch(t.Context(), base.Root))
	defer stop()
	if head, err, ok := next(); !ok || err != nil || head.Head != base.Head() {
		t.Fatalf("first snapshot: head=%d error=%v ok=%t", head.Head, err, ok)
	}
	if head, err, ok := next(); !ok || !errors.Is(err, ErrInvalidLog) || head.Head != 0 {
		t.Fatalf("invalid snapshot published: head=%d error=%v ok=%t", head.Head, err, ok)
	}
	if _, _, ok := next(); ok {
		t.Fatal("watch continued after the invalid snapshot")
	}
}

func TestIdleWatchBoundsStoreReads(t *testing.T) {
	for _, source := range []string{"local", "remote"} {
		t.Run(source, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				memory := NewMemoryStore()
				store := &publicObservationStore{store: memory}
				writer := kernelRuntime(t, Config{Store: store})
				program := lifecycleEchoProgram(t, writer, "test.local_watch")
				h := must(writer.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
				waitForKernelStep(t, t.Context(), h, 1)
				reader := writer
				if source == "remote" {
					reader = kernelRuntime(t, Config{Store: store})
				}
				var reads int
				store.read = func(ctx context.Context, root ProcessID, after LSN) iter.Seq2[Entry, error] {
					reads++
					return memory.Read(ctx, root, after)
				}
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				var updates int
				var stopped error
				for _, err := range reader.Watch(ctx, h.ID()) {
					if err != nil {
						stopped = err
						break
					}
					updates++
				}
				if updates != 1 || !errors.Is(stopped, context.DeadlineExceeded) || reads < 1 || reads > 5 {
					t.Fatalf("idle observer: updates=%d one-second reads=%d error=%v", updates, reads, stopped)
				}
			})
		})
	}
}

func TestWatchWakesAllLocalReadersWithoutPolling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		writer := kernelRuntime(t, Config{Store: NewMemoryStore()})
		program := lifecycleEchoProgram(t, writer, "test.wake_watchers")
		h := must(writer.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
		waitForKernelStep(t, t.Context(), h, 1)
		ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
		defer cancel()
		const readers = 3
		observed := make(chan error, readers)
		started := time.Now()
		for range readers {
			go func() {
				for state, err := range writer.Watch(ctx, h.ID()) {
					if err != nil {
						observed <- err
						return
					}
					if state.Processes[0].Termination.Valid() {
						observed <- nil
						return
					}
				}
				observed <- errors.New("watch stopped before termination")
			}()
		}
		synctest.Wait()
		if err := h.Answer(ctx, kernelWait().Key.ID(h.ID()), 42); err != nil {
			t.Fatal(err)
		}
		for range readers {
			if err := <-observed; err != nil {
				t.Fatal(err)
			}
		}
		if elapsed := time.Since(started); elapsed != 0 {
			t.Fatalf("local observers needed a timer to see a commit: %v", elapsed)
		}
	})
}

func TestFoldAdvancesAGrowingLogToTheSameInspection(t *testing.T) {
	runtime := kernelRuntime(t, Config{Store: NewMemoryStore(), CheckpointInterval: 1})
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	handle := must(runtime.Start(ctx, lifecycleEchoProgram(t, runtime, "test.fold"), StartRequest[int]{ID: hostStartID()}))
	for entry, err := range runtime.Follow(ctx, handle.ID(), 0) {
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := entry.Record.(Checkpoint); ok {
			break
		}
	}
	if err := handle.Answer(ctx, kernelWait().Key.ID(handle.ID()), 42); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Await(ctx); err != nil {
		t.Fatal(err)
	}
	history := must(runtime.History(ctx, handle.ID()))
	store := &integrityStore{}
	reader := kernelRuntime(t, Config{Store: store})
	var fold *Fold
	visited := LSN(0)
	visit := func(entry Entry, _ Inbox) error {
		if entry.LSN != visited+1 {
			t.Fatalf("visited position %d after %d", entry.LSN, visited)
		}
		visited = entry.LSN
		return nil
	}
	for end := 2; end <= len(history.Entries); end++ {
		prefix := Log{Root: history.Root, Entries: history.Entries[:end]}
		want, err := prefix.Inspect()
		if err != nil {
			continue
		}
		store.log = prefix
		if fold == nil {
			fold, err = reader.Fold(ctx, prefix.Root, visit)
		} else {
			err = fold.Advance(ctx, visit)
		}
		if err != nil {
			t.Fatalf("advance to %d: %v", prefix.Head(), err)
		}
		if got := must(fold.Inspect()); !reflect.DeepEqual(got, want) || visited != prefix.Head() {
			t.Fatalf("fold at %d = %+v, want %+v", prefix.Head(), got, want)
		}
	}
	if err := fold.Advance(ctx, visit); err != nil || fold.Head() != history.Head() {
		t.Fatalf("unchanged history: head=%d, err=%v", fold.Head(), err)
	}
}

func TestReapedDescendantsLeaveTheirUnknownEffectsOnTheRoot(t *testing.T) {
	runtime := kernelRuntime(t, Config{Store: NewMemoryStore(), CheckpointInterval: 1})
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	unknown := DispatcherFunc(func(_ context.Context, request EffectRequest, _ DeltaEmitter) (Settlement, error) {
		return NewSettlement(SettlementStatusUnknown, must(EncodePayload(request.ID().String())))
	})
	bind := func(name string, effects []Effect, children ...Program[Payload, Payload]) Program[Payload, Payload] {
		definition := &boundaryDefinition{descriptor: kernelDescriptor(t, name), step: func(_ context.Context, turn Turn) (Transition, error) {
			if turn.Step == 1 {
				return Yield(effects, kernelWait())
			}
			return Complete(must(EncodePayload(0)))
		}}
		return must(runtime.Build().Bind[int, int](BindingConfig{Definition: definition, Dispatcher: unknown, Children: children, Revision: "one"})).Erase()
	}
	call := func(name string) Effect { return must(NewDispatcherEffect(must(EncodePayload(name)), replayNever)) }
	start := func(key string, program Program[Payload, Payload]) Effect {
		return must(NewChildStartEffect(ChildSpec{Key: must(ParseChildKey(key)), Program: program.Ref(), Input: must(EncodePayload(0))}))
	}
	leaf := bind("test.leaf", []Effect{call("test.leaf")})
	effects := []Effect{call("test.middle")}
	for i := range 16 {
		effects = append(effects, start(fmt.Sprintf("leaf-%02d", i), leaf))
	}
	middle := bind("test.middle", effects, leaf)
	top := bind("test.top", []Effect{call("test.top"), start("middle", middle)}, middle)
	handle := must(runtime.Start(ctx, treeFixtureParent(t, runtime, false, Budget{}, top), StartRequest[int]{ID: hostStartID()}))
	topID := fixtureChild(handle.ID(), "child-0")
	middleID := fixtureChild(topID, "middle")
	type caller struct {
		process ProcessID
		program Program[Payload, Payload]
	}
	callers := []caller{{topID, top}, {middleID, middle}}
	for _, effect := range effects[1:] {
		spec, _ := effect.ChildStart()
		callers = append(callers, caller{must(middleID.Child(spec.Key)), leaf})
	}
	for view, err := range runtime.Watch(ctx, handle.ID()) {
		if err != nil {
			t.Fatal(err)
		}
		uncertain := 0
		for _, caller := range callers {
			if process, found := view.Process(caller.process); found && slices.ContainsFunc(process.PendingEffects, func(effect PendingEffect) bool { return effect.Outcome.Status() == SettlementStatusUnknown }) {
				uncertain++
			}
		}
		if uncertain == len(callers) {
			break
		}
	}
	if err := handle.Answer(ctx, kernelWait().Key.ID(topID), 1); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Await(ctx); err != nil {
		t.Fatal(err)
	}
	history := must(runtime.History(ctx, handle.ID()))
	var cut int
	for index, entry := range history.Entries {
		if _, ok := entry.Record.(Checkpoint); ok {
			cut = index
		}
	}
	for _, log := range []Log{history, {Root: history.Root, Entries: history.Entries[cut:]}} {
		view := must(log.Inspect())
		if len(view.Processes) != 1 {
			t.Fatalf("the exited descendants were not reaped: %+v", view.Processes)
		}
		reaped := view.Processes[0].ReapedEffects
		if len(reaped) != len(callers) {
			t.Fatalf("log from %d holds %d Unknown Effects of the reaped descendants, want %d", log.Entries[0].LSN, len(reaped), len(callers))
		}
		for index, want := range callers {
			id := EffectPosition{Step: 1}.ID(want.process)
			got := reaped[index]
			if got.Request.ID() != id || got.Request.ProgramRef() != want.program.Ref() || got.Outcome.Status() != SettlementStatusUnknown {
				t.Fatalf("log from %d attributes the Unknown Effect %s to %+v", log.Entries[0].LSN, id, got)
			}
			if input, output := must(got.Request.Effect().Payload().Decode[string]()), must(got.Outcome.Payload().Decode[string]()); input != want.program.Descriptor().Name() || output != id.String() {
				t.Fatalf("log from %d gives %s the call %q and the outcome %q", log.Entries[0].LSN, id, input, output)
			}
		}
	}
}
