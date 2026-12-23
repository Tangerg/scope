package run

import (
	"context"
	"testing"
	"testing/synctest"
)

func TestRuntimeRecoversATreeItWasFencedFrom(t *testing.T) {
	store := NewMemoryStore()
	first, second := kernelRuntime(t, Config{Store: store}), kernelRuntime(t, Config{Store: store})
	program := lifecycleEchoProgram(t, first, "test.failback")
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	handle := must(first.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
	waitForKernelStep(t, ctx, handle, 1)
	must(second.Recover(ctx, program, handle.ID()))
	if err := second.Close(ctx); err != nil {
		t.Fatal(err)
	}
	returned := must(first.Recover(ctx, program, handle.ID()))
	if head := must(first.Inspect(ctx, handle.ID())); head.Epoch != 3 {
		t.Fatalf("the tree came back at epoch %d", head.Epoch)
	}
	if err := returned.Answer(ctx, kernelWait().Key.ID(returned.ID()), 7); err != nil {
		t.Fatal(err)
	}
	if output := must(must(returned.Await(ctx)).Output()); output != 7 {
		t.Fatalf("output=%d", output)
	}
}

func TestReadingATakeoverCancelsFencedWorkThatCloseStillJoins(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := NewMemoryStore()
		first, second := kernelRuntime(t, Config{Store: store}), kernelRuntime(t, Config{Store: store})
		canceled, release := make(chan struct{}), make(chan struct{})
		program := lifecycleCallProgram(t, first, replayNever, DispatcherFunc(func(ctx context.Context, _ EffectRequest, _ DeltaEmitter) (Settlement, error) {
			<-ctx.Done()
			close(canceled)
			<-release
			return Settlement{}, ctx.Err()
		}))
		handle := must(first.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
		synctest.Wait()
		must(second.Recover(t.Context(), program, handle.ID()))
		must(first.Inspect(t.Context(), handle.ID()))
		<-canceled
		closed := make(chan error, 1)
		go func() { closed <- first.Close(t.Context()) }()
		synctest.Wait()
		select {
		case err := <-closed:
			t.Fatalf("Close abandoned a dispatch of the fenced writer: %v", err)
		default:
		}
		close(release)
		if err := <-closed; err != nil {
			t.Fatal(err)
		}
	})
}
