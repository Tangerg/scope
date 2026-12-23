package run

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestPauseHoldsEveryDescendantWithOneRecord(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runtime := kernelRuntime(t, Config{})
		late := newGatedChildStart(t, "test.late", false)
		root := must(runtime.Start(t.Context(), treeFixtureParent(t, runtime, false, Budget{},
			sleeperProgram(t, runtime, time.Hour).Erase(), lifecycleEchoProgram(t, runtime, "test.answered").Erase(),
			must(runtime.Build().Bind[int, int](BindingConfig{Definition: late, Revision: "late"})).Erase(),
		), StartRequest[int]{ID: hostStartID()}))
		<-late.entered
		synctest.Wait()
		ctx := t.Context()
		if err := root.Pause(ctx, "hold"); err != nil {
			t.Fatal(err)
		}
		close(late.proceed)
		sleeper, answered, started := fixtureChild(root.ID(), "child-0"), fixtureChild(root.ID(), "child-1"), fixtureChild(root.ID(), "child-2")
		if err := root.Answer(ctx, kernelWait().Key.ID(answered), 42); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Hour)
		synctest.Wait()
		held := must(runtime.Inspect(ctx, root.ID()))
		for process, steps := range map[ProcessID]uint64{root.ID(): 1, sleeper: 1, answered: 1, started: 0} {
			if member := processAt(t, held, process); member.Status != StatusPaused || member.Paused != process.IsRoot() || member.Usage.CommittedSteps != steps {
				t.Errorf("%s is %s after %d steps, paused itself: %t", process, member.Status, member.Usage.CommittedSteps, member.Paused)
			}
		}
		if err := root.Resume(ctx); err != nil {
			t.Fatal(err)
		}
		if exits := must(must(root.Await(ctx)).Output()); exits != 3 {
			t.Fatalf("resuming the root finished %d of its children", exits)
		}
		var controls []ControlKind
		for _, entry := range must(runtime.History(ctx, root.ID())).Entries {
			if control, ok := entry.Record.(ControlRequested); ok {
				controls = append(controls, control.Kind)
			}
		}
		if len(controls) != 2 || controls[0] != ControlKindPause || controls[1] != ControlKindResume {
			t.Fatalf("holding the tree recorded %v", controls)
		}
	})
}

func TestResumeEndsOnlyThePauseOfItsOwnProcess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runtime := kernelRuntime(t, Config{})
		ctx := t.Context()
		root := must(runtime.Start(ctx, treeFixtureProgram(t, runtime, 2, false, true, Budget{}), StartRequest[int]{ID: hostStartID()}))
		synctest.Wait()
		first, second := fixtureChild(root.ID(), "child-0"), fixtureChild(root.ID(), "child-1")
		expect := func(statuses map[ProcessID]Status) {
			t.Helper()
			view := must(runtime.Inspect(ctx, root.ID()))
			for process, status := range statuses {
				if member := processAt(t, view, process); member.Status != status {
					t.Errorf("%s is %s, want %s", process, member.Status, status)
				}
			}
		}
		if err := runtime.Process(first).Pause(ctx, "inspect one child"); err != nil {
			t.Fatal(err)
		}
		expect(map[ProcessID]Status{root.ID(): StatusWaiting, first: StatusPaused, second: StatusWaiting})
		if err := root.Pause(ctx, "hold all"); err != nil {
			t.Fatal(err)
		}
		if err := runtime.Process(second).Resume(ctx); !errors.Is(err, ErrInvalidProcessControl) {
			t.Fatalf("a child ended the pause of its parent: %v", err)
		}
		expect(map[ProcessID]Status{root.ID(): StatusPaused, first: StatusPaused, second: StatusPaused})
		if err := root.Resume(ctx); err != nil {
			t.Fatal(err)
		}
		expect(map[ProcessID]Status{root.ID(): StatusWaiting, first: StatusPaused, second: StatusWaiting})
		if err := runtime.Process(first).Resume(ctx); err != nil {
			t.Fatal(err)
		}
		expect(map[ProcessID]Status{first: StatusWaiting})
	})
}

func TestCleanupRunsBelowAPausedAncestor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runtime := kernelRuntime(t, Config{})
		helper := treeFixtureProgram(t, runtime, 0, false, false, Budget{}).Erase()
		worker := must(runtime.Build().Bind[int, int](BindingConfig{
			Definition: &boundaryDefinition{descriptor: kernelDescriptor(t, "test.cleaning"), step: func(_ context.Context, turn Turn) (Transition, error) {
				if waiting, held := holdUntilAsked(turn); held {
					return waiting, nil
				}
				if len(turn.Inbox.Messages()) == 0 {
					return Yield([]Effect{must(NewChildStartEffect(ChildSpec{Key: must(ParseChildKey("helper")), Program: helper.Ref(), Input: must(EncodePayload(0))}))})
				}
				return Terminate(), nil
			}},
			Children: []Program[Payload, Payload]{helper}, Revision: "graceful", TerminationGrace: testGrace,
		}))
		ctx := t.Context()
		root := must(runtime.Start(ctx, treeFixtureParent(t, runtime, false, Budget{}, worker.Erase()), StartRequest[int]{ID: hostStartID()}))
		synctest.Wait()
		if err := root.Pause(ctx, "hold"); err != nil {
			t.Fatal(err)
		}
		asked, cleaning := time.Now(), fixtureChild(root.ID(), "child-0")
		if err := root.Cancel(ctx, Cancellation{Target: cleaning, Reason: "stop"}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		view := must(runtime.Inspect(ctx, root.ID()))
		if ended := processAt(t, view, cleaning); ended.Status != StatusCanceled || ended.Usage.CommittedSteps != 3 || time.Since(asked) != 0 {
			t.Fatalf("the cleanup waited for its paused ancestor: %+v", ended)
		}
		if held := processAt(t, view, root.ID()); held.Status != StatusPaused || held.Usage.CommittedSteps != 1 {
			t.Fatalf("the exit of a child ended the pause of its parent: %+v", held)
		}
		if err := root.Resume(ctx); err != nil {
			t.Fatal(err)
		}
		if exits := must(must(root.Await(ctx)).Output()); exits != 1 {
			t.Fatalf("the resumed parent read %d exits", exits)
		}
	})
}
