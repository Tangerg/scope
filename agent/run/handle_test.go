package run

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
)

func TestCommandsWithoutAWriterGetTheVerdictOfTheLog(t *testing.T) {
	store := NewMemoryStore()
	runtime := kernelRuntime(t, Config{Store: store})
	echo := lifecycleEchoProgram(t, runtime, "test.address").Erase()
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	handle := must(runtime.Start(ctx, treeFixtureParent(t, runtime, false, Budget{}, echo, echo), StartRequest[int]{ID: hostStartID()}))
	child := func(name string) ProcessID { return must(handle.ID().Child(must(ParseChildKey(name)))) }
	reaped, live, absent := child("child-0"), child("child-1"), child("never-started")
	waitForWaits(t, ctx, runtime, handle.ID(), reaped, live)
	if err := runtime.Process(reaped).Answer(ctx, kernelWait().Key.ID(reaped), 42); err != nil {
		t.Fatal(err)
	}
	waitForReap(t, ctx, runtime, reaped)

	fresh := must(NewSignal(SignalConfig{ID: must(ParseSignalID("fresh")), Payload: must(EncodePayload(1))}))
	stop := func(process *Handle[Payload]) error {
		return process.Cancel(ctx, Cancellation{Target: process.ID(), Reason: "stop"})
	}
	deliver := func(process *Handle[Payload]) error {
		_, err := process.DeliverSignals(ctx, fresh)
		return err
	}
	answer := func(value int) func(*Handle[Payload]) error {
		return func(process *Handle[Payload]) error {
			return process.Answer(ctx, kernelWait().Key.ID(process.ID()), value)
		}
	}
	before := must(runtime.Inspect(ctx, handle.ID())).Head
	elsewhere := kernelRuntime(t, Config{Store: store})
	for _, test := range []struct {
		name    string
		process ProcessID
		command func(*Handle[Payload]) error
		want    error
		active  bool
	}{
		{name: "cancel a live process", process: live, command: stop, want: ErrProcessNotActive, active: true},
		{name: "answer a live process", process: live, command: answer(42), want: ErrProcessNotActive, active: true},
		{name: "answer a wait it does not offer", process: live, command: func(process *Handle[Payload]) error {
			return process.Answer(ctx, must(ParseWaitKey("another")).ID(process.ID()), 42)
		}, want: ErrWaitNotPending},
		{name: "repeat an admitted answer", process: reaped, command: answer(42)},
		{name: "change an admitted answer", process: reaped, command: answer(43), want: ErrSignalConflict},
		{name: "signal a finished process", process: reaped, command: deliver, want: ErrProcessFinished},
		{name: "cancel a finished process", process: reaped, command: stop, want: ErrProcessFinished},
		{name: "cancel an unknown process", process: absent, command: stop, want: ErrProcessNotFound},
		{name: "cancel an unknown tree", process: hostStartID().Root(), command: stop, want: ErrTreeNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := test.command(elsewhere.Process(test.process)); !errors.Is(err, test.want) {
				t.Errorf("another Runtime: %v, want %v", err, test.want)
			}
			if test.active {
				return
			}
			if err := test.command(runtime.Process(test.process)); !errors.Is(err, test.want) {
				t.Errorf("the writing Runtime: %v, want %v", err, test.want)
			}
		})
	}
	if after := must(runtime.Inspect(ctx, handle.ID())).Head; after != before {
		t.Fatalf("a verdict of the log advanced it from %d to %d", before, after)
	}
}

func TestAnswerReachesTheAddressedProcessInTheSubtree(t *testing.T) {
	runtime := kernelRuntime(t, Config{})
	echo := lifecycleEchoProgram(t, runtime, "test.sibling").Erase()
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	root := must(runtime.Start(ctx, treeFixtureParent(t, runtime, true, Budget{}, echo, echo), StartRequest[int]{ID: hostStartID()}))
	first, second := fixtureChild(root.ID(), "child-0"), fixtureChild(root.ID(), "child-1")
	waitForWaits(t, ctx, runtime, root.ID(), first, second)
	before, wait := must(runtime.Inspect(ctx, root.ID())).Head, kernelWait().Key.ID(second)
	if err := runtime.Process(first).Answer(ctx, wait, 42); !errors.Is(err, ErrWaitNotPending) {
		t.Fatalf("a process answered its sibling: %v", err)
	}
	if head := must(runtime.Inspect(ctx, root.ID())).Head; head != before {
		t.Fatalf("a refused answer advanced the log from %d to %d", before, head)
	}
	if err := root.Answer(ctx, wait, 42); err != nil {
		t.Fatal(err)
	}
	if output := must(must(must(runtime.Process(second).Await(ctx)).Output()).Decode[int]()); output != 42 {
		t.Fatalf("the addressed process ended with %d", output)
	}
	if waits := processAt(t, must(runtime.Inspect(ctx, root.ID())), first).Waits; len(waits) != 1 {
		t.Fatalf("the answer for its sibling left the other process with %d waits", len(waits))
	}
}

func TestAwaitReadsAReapedProcessFromTheLog(t *testing.T) {
	store := NewMemoryStore()
	runtime := kernelRuntime(t, Config{Store: store, CheckpointInterval: 1})
	leafProgram := lifecycleEchoProgram(t, runtime, "test.leaf").Erase()
	leaves := []string{"first", "second"}
	middleProgram := must(runtime.Build().Bind[int, int](BindingConfig{
		Definition: &boundaryDefinition{descriptor: kernelDescriptor(t, "test.middle"), step: func(_ context.Context, turn Turn) (Transition, error) {
			if turn.Step > uint64(len(leaves)) {
				return Complete(must(EncodePayload(0)))
			}
			return Yield([]Effect{must(NewChildStartEffect(ChildSpec{Key: must(ParseChildKey(leaves[turn.Step-1])), Program: leafProgram.Ref(), Input: must(EncodePayload(0))}))})
		}},
		Children: []Program[Payload, Payload]{leafProgram},
		Revision: "one",
	})).Erase()
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	handle := must(runtime.Start(ctx, treeFixtureParent(t, runtime, true, Budget{}, middleProgram), StartRequest[int]{ID: hostStartID()}))
	middle := fixtureChild(handle.ID(), "child-0")
	writer := runtime.writers.lookup(handle.ID())
	var members []*processState
	for index, name := range leaves {
		leaf := fixtureChild(middle, name)
		waitForWaits(t, ctx, runtime, handle.ID(), leaf)
		members = append(members, writer.process(leaf))
		if index == 0 {
			members = append(members, writer.process(middle))
		}
		if err := runtime.Process(leaf).Answer(ctx, kernelWait().Key.ID(leaf), index); err != nil {
			t.Fatal(err)
		}
	}
	waitForReap(t, ctx, runtime, middle)
	for _, member := range members {
		<-member.done
		writer.mu.RLock()
		want := member.result()
		writer.mu.RUnlock()
		for _, reader := range []*Runtime{runtime, kernelRuntime(t, Config{Store: store})} {
			got := must(reader.Process(want.ProcessID()).Await(ctx))
			if !got.Valid() || got.ProcessID() != want.ProcessID() || got.Usage() != want.Usage() || !got.Termination().equal(want.Termination()) ||
				!got.StartedAt().Equal(want.StartedAt()) || !got.FinishedAt().Equal(want.FinishedAt()) {
				t.Fatalf("the log restored %+v, want %+v", got, want)
			}
		}
	}
	if _, err := runtime.Process(must(handle.ID().Child(must(ParseChildKey("never-started"))))).Await(ctx); !errors.Is(err, ErrProcessNotFound) {
		t.Fatalf("awaiting an unknown process: %v", err)
	}
	misplaced := compacted(t, must(runtime.History(ctx, handle.ID())))
	misplaced.Entries[0].Record.(Checkpoint).Processes[0].ReapedChildren[0].SpawnLSN++
	if _, err := kernelRuntime(t, Config{Store: segmentStore{Store: store, segment: misplaced}}).Process(middle).Await(ctx); !errors.Is(err, ErrInvalidLog) {
		t.Fatalf("awaiting a process whose start the log does not hold where its checkpoint says: %v", err)
	}
}

type segmentStore struct {
	Store
	segment Log
}

func (s segmentStore) Load(context.Context, ProcessID) (Log, bool, error) {
	return s.segment, true, nil
}

func TestAwaitFollowsATreeItsRuntimeLearnsItLost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := NewMemoryStore()
		first, second := kernelRuntime(t, Config{Store: store}), kernelRuntime(t, Config{Store: store})
		program := lifecycleEchoProgram(t, first, "test.await_takeover")
		handle := must(first.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
		type awaited struct {
			result Result[int]
			err    error
		}
		returned := make(chan awaited, 1)
		go func() {
			result, err := handle.Await(t.Context())
			returned <- awaited{result: result, err: err}
		}()
		synctest.Wait()
		recovered := must(second.Recover(t.Context(), program, handle.ID()))
		must(first.Inspect(t.Context(), handle.ID()))
		synctest.Wait()
		if err := recovered.Answer(t.Context(), kernelWait().Key.ID(recovered.ID()), 42); err != nil {
			t.Fatal(err)
		}
		got := <-returned
		if got.err != nil || must(got.result.Output()) != 42 {
			t.Fatalf("the awaiting Handle lost the tree with its writer: %+v", got)
		}
	})
}

func TestHandleOutlivesItsRuntime(t *testing.T) {
	store := NewMemoryStore()
	runtime := kernelRuntime(t, Config{Store: store})
	program := lifecycleEchoProgram(t, runtime, "test.outlived")
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	handle := must(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
	waitForKernelStep(t, ctx, handle, 1)
	if err := runtime.Close(ctx); err != nil {
		t.Fatal(err)
	}
	var stopped *WriterError
	if err := handle.Answer(ctx, kernelWait().Key.ID(handle.ID()), 42); !errors.Is(err, ErrClosed) || !errors.Is(err, ErrProcessNotActive) || !errors.As(err, &stopped) {
		t.Fatalf("answering a closed Runtime: %v", err)
	}
	successor := kernelRuntime(t, Config{Store: store})
	recovered := must(successor.Recover(ctx, program, handle.ID()))
	if err := recovered.Answer(ctx, kernelWait().Key.ID(recovered.ID()), 42); err != nil {
		t.Fatal(err)
	}
	must(recovered.Await(ctx))
	if err := handle.Answer(ctx, kernelWait().Key.ID(handle.ID()), 42); err != nil {
		t.Fatalf("the closed Runtime cannot confirm what its successor admitted: %v", err)
	}
	if output := must(must(handle.Await(ctx)).Output()); output != 42 {
		t.Fatalf("output=%d", output)
	}
}

func TestAnswerIsConfirmedWhenItsAcknowledgmentIsLost(t *testing.T) {
	store := NewMemoryStore()
	cause := errors.New("answer acknowledgment lost")
	runtime := kernelRuntime(t, Config{Store: &lifecycleFaultStore{store: store, kind: RecordKindSignalAdmitted, cause: cause, commitFirst: true}})
	program := lifecycleEchoProgram(t, runtime, "test.lost_answer")
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	handle := must(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
	waitForKernelStep(t, ctx, handle, 1)
	if err := handle.Answer(ctx, kernelWait().Key.ID(handle.ID()), 42); err != nil {
		t.Fatalf("the log holds the answer: %v", err)
	}
	if _, err := handle.Await(ctx); !errors.Is(err, cause) {
		t.Fatalf("the writer outlived an unacknowledged append: %v", err)
	}
	recovered := must(kernelRuntime(t, Config{Store: store}).Recover(ctx, program, handle.ID()))
	if output := must(must(recovered.Await(ctx)).Output()); output != 42 {
		t.Fatalf("output=%d", output)
	}
}

func waitForWaits(t *testing.T, ctx context.Context, runtime *Runtime, root ProcessID, processes ...ProcessID) {
	t.Helper()
	for view, err := range runtime.Watch(ctx, root) {
		if err != nil {
			t.Fatal(err)
		}
		waiting := 0
		for _, id := range processes {
			if process, found := view.Process(id); found && len(process.Waits) != 0 {
				waiting++
			}
		}
		if waiting == len(processes) {
			return
		}
	}
	t.Fatal("the tree exited before every process waited")
}

func waitForReap(t *testing.T, ctx context.Context, runtime *Runtime, id ProcessID) {
	t.Helper()
	for view, err := range runtime.Watch(ctx, id.Root()) {
		if err != nil {
			t.Fatal(err)
		}
		if _, found := view.Process(id); !found {
			return
		}
	}
	t.Fatalf("%s was never reaped", id)
}
