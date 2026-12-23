package run

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
)

func TestReleaseTreeJoinsTheExitedWriterWithoutRetainingTheRuntimeLock(t *testing.T) {
	for _, test := range []struct {
		name    string
		cancel  bool
		replace bool
		want    error
	}{
		{name: "join"},
		{name: "cancellation", cancel: true, want: context.Canceled},
		{name: "replacement", replace: true, want: ErrTreeNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				log := integrityInitialLog(t)
				started := log.Entries[0].Record.(Started)
				terminal := Termination{output: started.Input}
				log = integrityAppend(log,
					Stepped{Process: log.Root, Step: 1, Transition: must(Complete(terminal.output)), At: recordedNow()},
					Exited{Process: log.Root, Termination: terminal, At: started.At})
				state := must(log.fold(nil))
				writer := newTreeWriter(t.Context(), nil, state)
				defer writer.cancel()
				runtime := new(Runtime)
				runtime.writers.writers = map[ProcessID]*treeWriter{log.Root: writer}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				returned := make(chan error, 1)
				go func() { returned <- runtime.ReleaseTree(ctx, log.Root) }()
				synctest.Wait()
				select {
				case err := <-returned:
					t.Fatalf("release returned before the exited writer stopped: %v", err)
				default:
				}
				if runtime.writers.lookup(log.Root) == nil {
					t.Fatal("release dropped ownership before the writer stopped")
				}
				if test.replace {
					replacement := newTreeWriter(t.Context(), nil, state)
					defer replacement.cancel()
					runtime.writers.writers[log.Root] = replacement
				}
				if test.cancel {
					cancel()
				} else {
					close(writer.done)
				}
				if err := <-returned; !errors.Is(err, test.want) {
					t.Fatalf("release error=%v, want %v", err, test.want)
				}
				present := runtime.writers.lookup(log.Root) != nil
				if present != (test.cancel || test.replace) {
					t.Fatalf("release changed the wrong ownership: present=%t", present)
				}
			})
		})
	}
}
