package run

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
)

func TestReadyOrderSurvivesCheckpointAndRepeatedWakes(t *testing.T) {
	state := must(integrityInitialLog(t).fold(nil))
	writer := newTreeWriter(t.Context(), kernelRuntime(t, Config{CheckpointInterval: 1}), state)
	defer writer.stop()
	child := func(name string) *processState {
		key := must(ParseChildKey(name))
		start := state.rootProcess.started
		start.Process = must(start.Process.Child(key))
		p := newProcessState(start)
		state.rootProcess.retain(key, p)
		writer.enqueue(p)
		writer.enqueue(p)
		return p
	}
	first, middle, last := child("first"), child("middle"), child("last")
	writer.enqueue(first)
	writer.stepsSinceCheckpoint = 1
	if writer.next() != nil {
		t.Fatal("started a step while the checkpoint was waiting")
	}

	// Cancellation can make an existing queue member eligible, including
	// the last one. Rescheduling it must not change its position.
	stop := Termination{cause: TerminationCauseHostCancellation, reason: "stop"}
	for _, p := range []*processState{last, middle} {
		p.terminate(stop)
		writer.stopSubtree(p)
	}
	if writer.next() != middle || writer.next() != last || writer.next() != nil {
		t.Fatal("terminal processes did not drain once in queue order")
	}
	after := child("after")
	// The last running callback of a draining process can finish after
	// the writer has already scanned the whole queue.
	writer.enqueue(last)
	if writer.next() != last || writer.next() != nil {
		t.Fatal("missed a terminal wake behind a deferred prefix")
	}
	writer.stepsSinceCheckpoint = 0
	if writer.next() != first {
		t.Fatal("checkpoint displaced the first runnable process")
	}
	writer.enqueue(first)
	writer.enqueue(first)
	if writer.next() != after || writer.next() != first || writer.next() != nil {
		t.Fatal("a fresh wake duplicated a process or jumped the queue")
	}

	writer.enqueue(first)
	first.paused = true
	if !writer.advanceNext() || !writer.idle() || writer.next() != nil {
		t.Fatal("a pause after enqueue did not suppress dispatch")
	}
	first.paused = false
	writer.enqueue(first)
	if writer.next() != first || writer.next() != nil {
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
			return Complete(0, must(EncodePayload(42)))
		}}
		program := must(runtime.Build().Bind[int, int](BindingConfig{Definition: definition, Revision: "one"}))
		handle := must(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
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
		if root := must(runtime.Inspect(ctx, handle.ID())).Processes[0]; root.Status != StatusDraining || root.Usage != (Usage{}) {
			t.Fatalf("running step was committed or abandoned: %+v", root)
		}
		finish()
		result := must(handle.Await(ctx))
		if result.Termination().Status() != StatusCanceled || result.Usage() != (Usage{}) {
			t.Fatalf("late output superseded cancellation: %+v", result)
		}
		log := must(runtime.History(ctx, handle.ID()))
		if err := runtime.VerifyRecovery(ctx, program, log); err != nil {
			t.Fatal(err)
		}
	})
}
