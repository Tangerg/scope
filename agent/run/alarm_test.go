package run

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func sleeperProgram(t testing.TB, runtime *Runtime, pause time.Duration) Program[int, int] {
	t.Helper()
	return must(runtime.Build().Bind[int, int](BindingConfig{Revision: "sleeper", Definition: &boundaryDefinition{
		descriptor: kernelDescriptor(t, "test.sleeper"),
		step: func(_ context.Context, turn Turn) (Transition, error) {
			if turn.Step == 1 {
				return YieldUntil(turn.At.Add(pause), nil)
			}
			return Complete(must(EncodePayload(len(turn.Inbox.messages) + len(turn.Inbox.signals))))
		},
	}}))
}

func inspectRoot(t testing.TB, runtime *Runtime, root ProcessID) ProcessInspection {
	t.Helper()
	process, found := must(runtime.Inspect(t.Context(), root)).Process(root)
	if !found {
		t.Fatal("the root is missing from its own tree")
	}
	return process
}

func TestYieldUntilEndsAtItsInstantOrTheFirstMessage(t *testing.T) {
	for _, test := range []struct {
		name     string
		signal   bool
		messages int
		elapsed  time.Duration
	}{
		{name: "instant", elapsed: time.Hour},
		{name: "message", signal: true, messages: 1, elapsed: time.Minute},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				started := time.Now()
				runtime := kernelRuntime(t, Config{})
				handle := must(runtime.Start(t.Context(), sleeperProgram(t, runtime, time.Hour), StartRequest[int]{ID: hostStartID()}))
				synctest.Wait()
				if asleep := inspectRoot(t, runtime, handle.ID()); asleep.Status != StatusWaiting || !asleep.WakeAt.Equal(started.Add(time.Hour)) {
					t.Fatalf("a sleeping process reports %s until %v", asleep.Status, asleep.WakeAt)
				}
				time.Sleep(time.Minute)
				if test.signal {
					must(handle.DeliverSignals(t.Context(), must(NewSignal(SignalConfig{ID: must(ParseSignalID("early")), Payload: must(EncodePayload(1))}))))
				}
				if messages := must(must(handle.Await(t.Context())).Output()); messages != test.messages || time.Since(started) != test.elapsed {
					t.Fatalf("woke with %d messages after %v", messages, time.Since(started))
				}
			})
		})
	}
}

func TestAlarmSurvivesItsWriter(t *testing.T) {
	for _, test := range []struct {
		name     string
		interval uint64
		downtime time.Duration
		elapsed  time.Duration
	}{
		{name: "log", downtime: time.Minute, elapsed: time.Hour},
		{name: "checkpoint", interval: 1, downtime: time.Minute, elapsed: time.Hour},
		{name: "passed while no writer ran", interval: 1, downtime: 3 * time.Hour, elapsed: 3 * time.Hour},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				started, store := time.Now(), NewMemoryStore()
				first := kernelRuntime(t, Config{Store: store, CheckpointInterval: test.interval})
				handle := must(first.Start(t.Context(), sleeperProgram(t, first, time.Hour), StartRequest[int]{ID: hostStartID()}))
				synctest.Wait()
				if err := first.Close(t.Context()); err != nil {
					t.Fatal(err)
				}
				time.Sleep(test.downtime)
				second := kernelRuntime(t, Config{Store: store})
				recovered := must(second.Recover(t.Context(), sleeperProgram(t, second, time.Hour), handle.ID()))
				must(must(recovered.Await(t.Context())).Output())
				if elapsed := time.Since(started); elapsed != test.elapsed {
					t.Fatalf("the alarm rang after %v", elapsed)
				}
				log := must(second.History(t.Context(), handle.ID()))
				if err := second.VerifyRecovery(t.Context(), sleeperProgram(t, second, time.Hour), log); err != nil {
					t.Fatalf("replay read another clock: %v", err)
				}
			})
		})
	}
}

func TestPausedProcessHoldsItsAlarm(t *testing.T) {
	for name, limit := range map[string]time.Duration{"without a deadline": 0, "before its deadline": 3 * time.Hour} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				started := time.Now()
				runtime := kernelRuntime(t, Config{})
				request := StartRequest[int]{ID: hostStartID()}
				if limit != 0 {
					request.Deadline = started.Add(limit)
				}
				handle := must(runtime.Start(t.Context(), sleeperProgram(t, runtime, time.Hour), request))
				synctest.Wait()
				if err := handle.Pause(t.Context(), "hold"); err != nil {
					t.Fatal(err)
				}
				time.Sleep(2 * time.Hour)
				synctest.Wait()
				if held := inspectRoot(t, runtime, handle.ID()); held.Status != StatusPaused || held.Usage.CommittedSteps != 1 {
					t.Fatalf("a paused process stepped: %+v", held)
				}
				if err := handle.Resume(t.Context()); err != nil {
					t.Fatal(err)
				}
				must(must(handle.Await(t.Context())).Output())
				if elapsed := time.Since(started); elapsed != 2*time.Hour {
					t.Fatalf("the passed alarm rang %v after the start", elapsed)
				}
			})
		})
	}
}

func TestLogRejectsAStepBeforeItsAlarm(t *testing.T) {
	log := integrityInitialLog(t)
	at := log.Entries[0].Record.(Started).At
	asleep := integrityAppend(log, Stepped{Process: log.Root, Step: 1, At: at, Transition: must(YieldUntil(at.Add(time.Hour), nil))})
	wake := func(at time.Time) error {
		return integrityAppend(asleep, Stepped{Process: log.Root, Step: 2, At: at, Transition: must(Continue())}).Validate()
	}
	signaled := integrityAppend(asleep, SignalAdmitted{Process: log.Root, At: at, Signal: must(NewSignal(SignalConfig{ID: must(ParseSignalID("early")), Payload: must(EncodePayload(1))}))})
	if awake := must(signaled.Inspect()).Processes[0]; awake.Status != StatusRunning || !awake.WakeAt.IsZero() {
		t.Fatalf("a message left the process %s until %v", awake.Status, awake.WakeAt)
	}
	if err := wake(at.Add(time.Hour)); err != nil {
		t.Fatalf("a due step was rejected: %v", err)
	}
	if err := wake(at.Add(time.Hour - 1)); !errors.Is(err, ErrInvalidLog) {
		t.Fatalf("an early step was admitted: %v", err)
	}
	if _, err := YieldUntil(time.Time{}, nil); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("an absent instant was admitted: %v", err)
	}
}

func TestStartDeadlineSurvivesItsWriter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started, store := time.Now(), NewMemoryStore()
		first := kernelRuntime(t, Config{Store: store, CheckpointInterval: 1})
		request := StartRequest[int]{ID: hostStartID(), Deadline: started.Add(time.Hour)}
		handle := must(first.Start(t.Context(), treeFixtureProgram(t, first, 1, true, true, Budget{}), request))
		synctest.Wait()
		if retried := must(first.Start(t.Context(), treeFixtureProgram(t, first, 1, true, true, Budget{}), request)); retried.ID() != handle.ID() {
			t.Fatal("a retry with the same deadline started another tree")
		}
		later := request
		later.Deadline = request.Deadline.Add(time.Second)
		if _, err := first.Start(t.Context(), treeFixtureProgram(t, first, 1, true, true, Budget{}), later); err == nil {
			t.Fatal("a retry changed the accepted deadline")
		}
		if err := first.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		second := kernelRuntime(t, Config{Store: store})
		recovered := must(second.Recover(t.Context(), treeFixtureProgram(t, second, 1, true, true, Budget{}), handle.ID()))
		if err := recovered.Pause(t.Context(), "a pause does not stop the clock"); err != nil {
			t.Fatal(err)
		}
		termination := must(recovered.Await(t.Context())).Termination()
		if termination.Cause() != TerminationCauseHostDeadline || time.Since(started) != time.Hour {
			t.Fatalf("ended with %s after %v", termination.Cause(), time.Since(started))
		}
	})
}

func TestChildTimeoutSurvivesItsWriter(t *testing.T) {
	for name, interval := range map[string]uint64{"log": 0, "checkpoint": 1} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				started, store := time.Now(), NewMemoryStore()
				key := must(ParseChildKey("child"))
				bounding := func(runtime *Runtime) Program[int, int] {
					child := ChildBinding{Program: treeFixtureProgram(t, runtime, 0, true, false, Budget{}).Erase(), Timeout: time.Hour}
					start := must(NewChildStartEffect(must(child.Spec(key, must(EncodePayload(0))))))
					return must(runtime.Build().Bind[int, int](BindingConfig{
						Definition: &boundaryDefinition{descriptor: kernelDescriptor(t, "test.bounding"), step: func(_ context.Context, turn Turn) (Transition, error) {
							if turn.Step == 1 {
								return Yield([]Effect{start})
							}
							return Complete(must(EncodePayload(0)))
						}},
						Children: []Program[Payload, Payload]{child.Program}, Revision: "bounding", Configuration: child,
					}))
				}
				first := kernelRuntime(t, Config{Store: store, CheckpointInterval: interval})
				handle := must(first.Start(t.Context(), bounding(first), StartRequest[int]{ID: hostStartID()}))
				synctest.Wait()
				if err := first.Close(t.Context()); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Minute)
				second := kernelRuntime(t, Config{Store: store})
				recovered := must(second.Recover(t.Context(), bounding(second), handle.ID()))
				must(must(recovered.Await(t.Context())).Output())
				if elapsed := time.Since(started); elapsed != time.Hour {
					t.Fatalf("the child ran for %v", elapsed)
				}
				log := must(second.History(t.Context(), handle.ID()))
				bounded := must(handle.ID().Child(key))
				for _, entry := range log.Entries {
					if exited, ok := entry.Record.(Exited); ok && exited.Process == bounded && exited.Termination.Cause() != TerminationCauseParentDeadline {
						t.Fatalf("the child ended with %s", exited.Termination.Cause())
					}
				}
				if err := second.VerifyRecovery(t.Context(), bounding(second), log); err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}
