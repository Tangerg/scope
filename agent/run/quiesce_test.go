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

func newGatedChildStart(t testing.TB, name string, hold bool) *gatedChildStart {
	return &gatedChildStart{
		treeFixtureDefinition: &treeFixtureDefinition{descriptor: kernelDescriptor(t, name), hold: hold},
		entered:               make(chan struct{}), proceed: make(chan struct{}),
	}
}

func (g *gatedChildStart) Start(input Payload) (Execution, error) {
	close(g.entered)
	<-g.proceed
	return g.treeFixtureDefinition.Start(input)
}

func TestQuiesceHoldsOnlyATreeAtRest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runtime := kernelRuntime(t, Config{})
		joining := newGatedChildStart(t, "test.joining", true)
		release := sync.OnceFunc(func() { close(joining.proceed) })
		defer release()
		waiting := must(runtime.Build().Bind[int, int](BindingConfig{Definition: &treeFixtureDefinition{descriptor: kernelDescriptor(t, "test.waiting"), hold: true}, Revision: "child"}))
		slow := must(runtime.Build().Bind[int, int](BindingConfig{Definition: joining, Revision: "child"}))
		ctx := t.Context()
		handle := must(runtime.Start(ctx, treeFixtureParent(t, runtime, false, Budget{}, waiting.Erase(), slow.Erase()), StartRequest[int]{ID: hostStartID()}))
		<-joining.entered
		observed := must(runtime.Inspect(ctx, handle.ID()))
		if held, err := handle.TryQuiesce(ctx, observed, "joining"); err != nil || held {
			t.Fatalf("a tree with an unfinished child start was at rest: held=%t err=%v", held, err)
		}
		release()
		synctest.Wait()
		if held, err := handle.TryQuiesce(ctx, observed, "stale"); err != nil || held {
			t.Fatalf("a stale observation held the tree: held=%t err=%v", held, err)
		}
		parked := must(runtime.Inspect(ctx, handle.ID()))
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := handle.TryQuiesce(canceled, parked, "canceled"); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if held, err := handle.TryQuiesce(ctx, parked, "handoff"); err != nil || !held {
			t.Fatalf("a parked tree was not held: held=%t err=%v", held, err)
		}
		held := must(runtime.Inspect(ctx, handle.ID()))
		if held.Head != parked.Head+1 || len(held.Processes) != 3 {
			t.Fatalf("the handoff is not one record after the observed head: %+v", held)
		}
		for _, process := range held.Processes {
			if process.Status != StatusPaused || !process.ID.IsRoot() && len(process.Waits) != 1 {
				t.Fatalf("a member is not held with its waits: %+v", process)
			}
		}
		entries := must(runtime.History(ctx, handle.ID())).Entries
		if pause, ok := entries[len(entries)-1].Record.(ControlRequested); !ok || pause.Process != handle.ID() || pause.Kind != ControlKindPause || pause.Reason != "handoff" {
			t.Fatalf("the tree was held by %+v", entries[len(entries)-1].Record)
		}
		if again, err := handle.TryQuiesce(ctx, held, "handoff"); err != nil || !again || must(runtime.Inspect(ctx, handle.ID())).Head != held.Head {
			t.Fatalf("a held tree was not confirmed as it is: held=%t err=%v", again, err)
		}
		if err := handle.Resume(ctx); err != nil {
			t.Fatal(err)
		}
		for _, process := range must(runtime.Inspect(ctx, handle.ID())).Processes {
			if process.Status != StatusWaiting {
				t.Fatalf("one Resume left a member held: %+v", process)
			}
		}
	})
}

func TestQuiesceNeedsARootHandleAndAnInspectionOfItsTree(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runtime := kernelRuntime(t, Config{})
		program := treeFixtureProgram(t, runtime, 1, false, true, Budget{})
		ctx := t.Context()
		first := must(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
		second := must(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
		synctest.Wait()
		child := runtime.Process(must(first.ID().Child(must(ParseChildKey("child-0")))))
		own, other := must(runtime.Inspect(ctx, first.ID())), must(runtime.Inspect(ctx, second.ID()))
		for name, quiesce := range map[string]func() (bool, error){
			"child handle":            func() (bool, error) { return child.TryQuiesce(ctx, own, "hold") },
			"inspection of a sibling": func() (bool, error) { return first.TryQuiesce(ctx, other, "hold") },
			"no reason":               func() (bool, error) { return first.TryQuiesce(ctx, own, "") },
		} {
			if held, err := quiesce(); held || !errors.Is(err, ErrInvalidProcessControl) {
				t.Errorf("%s: held=%t err=%v", name, held, err)
			}
		}
		if head := must(runtime.Inspect(ctx, first.ID())).Head; head != own.Head {
			t.Fatalf("a refused request advanced the log from %d to %d", own.Head, head)
		}
	})
}
