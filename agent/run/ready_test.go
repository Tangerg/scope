package run

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
)

func TestReadyOrderSurvivesCheckpointAndRepeatedWakes(t *testing.T) {
	state := controlValue(integrityInitialLog(t).fold(nil))
	tree := newTreeWriter(t.Context(), kernelRuntime(t, Config{CheckpointInterval: 1}), state)
	defer tree.stop()
	child := func(name string) *processState {
		key := controlValue(ParseChildKey(name))
		start := state.rootProcess.started
		start.Process = controlValue(start.Process.Child(key))
		p := newProcessState(start)
		state.rootProcess.retain(key, p)
		tree.enqueue(p)
		tree.enqueue(p)
		return p
	}
	first, middle, last := child("first"), child("middle"), child("last")
	tree.enqueue(first)
	tree.checkpointAfter = 1
	if tree.dequeue() != nil {
		t.Fatal("started a step while the checkpoint was waiting")
	}

	// Cancellation can make an existing queue member eligible, including
	// the last one. Rescheduling it must not change its position.
	stop := Termination{cause: TerminationCauseHostCancellation, reason: "stop"}
	for _, p := range []*processState{last, middle} {
		p.terminate(stop)
		tree.stopSubtree(p)
	}
	if tree.dequeue() != middle || tree.dequeue() != last || tree.dequeue() != nil {
		t.Fatal("terminal processes did not drain once in queue order")
	}
	after := child("after")
	// The last running callback of a draining process can finish after
	// the writer has already scanned the whole queue.
	tree.enqueue(last)
	if tree.dequeue() != last || tree.dequeue() != nil {
		t.Fatal("missed a terminal wake behind a deferred prefix")
	}
	tree.checkpointAfter = 0
	if tree.dequeue() != first {
		t.Fatal("checkpoint displaced the first runnable process")
	}
	tree.enqueue(first)
	tree.enqueue(first)
	if tree.dequeue() != after || tree.dequeue() != first || tree.dequeue() != nil {
		t.Fatal("a fresh wake duplicated a process or jumped the queue")
	}

	tree.enqueue(first)
	first.paused = true
	if !tree.advanceNext() || !tree.idle() || tree.dequeue() != nil {
		t.Fatal("a pause after enqueue did not suppress dispatch")
	}
	first.paused = false
	tree.enqueue(first)
	if tree.dequeue() != first || tree.dequeue() != nil {
		t.Fatal("resume lost a process after draining the last entry")
	}
}

func TestCancellationWaitsForTheOnlyRunningStepAndDiscardsItsLateResult(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
		defer cancel()
		entered, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
		finish := sync.OnceFunc(func() { close(release) })
		defer finish()
		runtime := kernelRuntime(t, Config{})
		definition := &boundaryDefinition{descriptor: kernelDescriptor(t, "test.step_owner"), step: func(ctx context.Context, _ Turn) (Transition, error) {
			close(entered)
			<-ctx.Done()
			close(canceled)
			<-release
			return Complete(0, controlValue(EncodePayload(42)))
		}}
		program := controlValue(runtime.Build().Bind[int, int](BindingConfig{Definition: definition, Revision: "one"}))
		handle := controlValue(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
		<-entered
		if err := handle.Pause(ctx, "hold"); err != nil {
			t.Fatal(err)
		}
		if err := handle.Resume(ctx); err != nil {
			t.Fatal(err)
		}
		if err := handle.Cancel(ctx, Cancellation{Target: handle.ID(), Reason: "stop"}); err != nil {
			t.Fatal(err)
		}
		<-canceled
		synctest.Wait()
		if root := controlValue(runtime.Inspect(ctx, handle.ID())).Processes[0]; root.Status != StatusDraining || root.Usage != (Usage{}) {
			t.Fatalf("running step was committed or abandoned: %+v", root)
		}
		finish()
		result := controlValue(handle.Await(ctx))
		if result.Termination().Status() != StatusCanceled || result.Usage() != (Usage{}) {
			t.Fatalf("late output superseded cancellation: %+v", result)
		}
		log := controlValue(runtime.History(ctx, handle.ID()))
		if err := runtime.VerifyRecovery(ctx, program, log); err != nil {
			t.Fatal(err)
		}
	})
}
