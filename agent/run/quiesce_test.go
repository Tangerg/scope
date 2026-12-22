package run

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
)

type gatedChildStart struct {
	*treeFixtureDefinition
	entered chan struct{}
	proceed chan struct{}
}

func (g *gatedChildStart) Start(input Payload) (Execution, error) {
	close(g.entered)
	<-g.proceed
	return g.treeFixtureDefinition.Start(input)
}

func TestQuiesceIncludesAJoiningChildAndAllDurableWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runtime := kernelRuntime(t, Config{})
		joining := &gatedChildStart{
			treeFixtureDefinition: &treeFixtureDefinition{descriptor: kernelDescriptor(t, "test.joining"), hold: true},
			entered:               make(chan struct{}), proceed: make(chan struct{}),
		}
		release := sync.OnceFunc(func() { close(joining.proceed) })
		defer release()
		waiting := treeFixtureProgram(t, runtime, 0, true, false, Budget{})
		slow := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: joining, Revision: "child"}))
		children := []Program[Payload, Payload]{waiting.Erase(), slow.Erase()}
		parent := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{
			Definition: &treeFixtureDefinition{descriptor: kernelDescriptor(t, "test.parent"), children: children},
			Children:   children,
			Revision:   "parent",
		}))
		ctx := t.Context()
		handle := controlValue(runtime.Start(ctx, parent, StartRequest[int]{ID: hostStartID()}))
		<-joining.entered
		observed := controlValue(runtime.Inspect(ctx, handle.ID()))
		if _, held, err := handle.TryQuiesce(ctx, observed, "joining"); err != nil || held {
			t.Fatalf("capture crossed unfinished child admission: held=%t err=%v", held, err)
		}
		release()
		synctest.Wait()
		if _, held, err := handle.TryQuiesce(ctx, observed, "stale"); err != nil || held {
			t.Fatalf("stale observation changed the tree: held=%t err=%v", held, err)
		}
		parked := controlValue(runtime.Inspect(ctx, handle.ID()))
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		if _, _, err := handle.TryQuiesce(canceled, parked, "canceled"); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		cut, held, err := handle.TryQuiesce(ctx, parked, "handoff")
		if err != nil || !held {
			t.Fatalf("quiesce parked tree: held=%t err=%v", held, err)
		}
		view := controlValue(cut.Inspect())
		if view.Epoch != handle.Epoch() || len(view.Processes) != 3 {
			t.Fatalf("incomplete cut: %+v", view)
		}
		for _, process := range view.Processes {
			if process.Status != StatusPaused || process.ID != handle.ID() && len(process.Waits) != 1 {
				t.Fatalf("member not parked with its waits: %+v", process)
			}
		}
		var pauses int
		for _, entry := range cut.Entries {
			if c, ok := entry.Record.(ControlRequested); ok && c.Kind == ControlPause {
				if c.Reason != "handoff" {
					t.Fatalf("canceled capture changed the tree: %+v", c)
				}
				pauses++
			}
		}
		if pauses != len(view.Processes) {
			t.Fatalf("got %d pause records", pauses)
		}
		if err := handle.Resume(ctx); err != nil {
			t.Fatal(err)
		}
		live := controlValue(runtime.History(ctx, handle.ID()))
		if live.Head() <= cut.Head() {
			t.Fatal("resuming failed to advance past the captured head")
		}
	})
}
