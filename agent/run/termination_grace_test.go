package run

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

const testGrace = 10 * time.Second

func gracefulProgram(t testing.TB, runtime *Runtime, dispatcher Dispatcher, step func(context.Context, Turn) (Transition, error)) Program[int, int] {
	t.Helper()
	return must(runtime.Build().Bind[int, int](BindingConfig{
		Definition: &boundaryDefinition{descriptor: kernelDescriptor(t, "test.graceful"), step: step},
		Dispatcher: dispatcher, Revision: "graceful", TerminationGrace: testGrace,
	}))
}

func namedEffect(name string, policy EffectPolicy) Effect {
	return must(NewDispatcherEffect(must(EncodePayload(name)), policy))
}

func effectName(request EffectRequest) string {
	return must(request.Effect().Payload().Decode[string]())
}

func holdUntilAsked(turn Turn) (Transition, bool) {
	if turn.RequestedTermination.Valid() {
		return Transition{}, false
	}
	return must(Yield(turn.Messages.Len(), nil, kernelWait())), true
}

func TestRequestedTerminationRunsCleanupBeforeTheProcessEnds(t *testing.T) {
	broken := NewFailureClassification(FailureKindExternal, "test.cleanup").Failure("cleanup failed")
	for _, test := range []struct {
		name   string
		finish func(int) (Transition, error)
		status Status
	}{
		{"terminate", Terminate, StatusCanceled},
		{"complete with partial output", func(consumed int) (Transition, error) { return Complete(consumed, must(EncodePayload(7))) }, StatusCompleted},
		{"fail", func(consumed int) (Transition, error) { return Fail(consumed, broken) }, StatusFailed},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				interrupted := make(chan struct{})
				dispatcher := DispatcherFunc(func(ctx context.Context, request EffectRequest, _ DeltaEmitter) (Settlement, error) {
					if effectName(request) == "work" {
						<-ctx.Done()
						close(interrupted)
						return Settlement{}, ctx.Err()
					}
					select {
					case <-interrupted:
						return NewSettlement(SettlementStatusSucceeded, nullPayload)
					case <-ctx.Done():
						return Settlement{}, errors.New("the canceled work kept running beside its cleanup")
					}
				})
				var asked Termination
				runtime := kernelRuntime(t, Config{CheckpointInterval: 1})
				program := gracefulProgram(t, runtime, dispatcher, func(_ context.Context, turn Turn) (Transition, error) {
					switch {
					case turn.Step == 1:
						return Yield(0, []Effect{namedEffect("work", replayNever)})
					case turn.Messages.Len() == 0:
						asked = turn.RequestedTermination
						return Yield(0, []Effect{namedEffect("cleanup", replayNever)})
					default:
						return test.finish(turn.Messages.Len())
					}
				})
				handle := must(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
				synctest.Wait()
				request := Cancellation{Target: handle.ID(), Reason: "user stopped", CorrelationID: "request-1"}
				if err := handle.Cancel(t.Context(), request); err != nil {
					t.Fatal(err)
				}
				result := must(handle.Await(t.Context()))
				if asked.Cause() != TerminationCauseHostCancellation || asked.Reason() != request.Reason || asked.CorrelationID() != request.CorrelationID {
					t.Fatalf("cleanup was told %+v", asked)
				}
				if result.Termination().Status() != test.status {
					t.Fatalf("ended %s, want %s", result.Termination().Status(), test.status)
				}
				if test.status == StatusCanceled && !result.Termination().equal(asked) {
					t.Fatalf("ended with %+v instead of what was asked", result.Termination())
				}
				if err := must(runtime.History(t.Context(), handle.ID())).Validate(); err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}

func TestGraceBoundsCleanupAndKillSkipsIt(t *testing.T) {
	for _, test := range []struct {
		name    string
		end     func(*Handle[int], context.Context) error
		cause   TerminationCause
		elapsed time.Duration
	}{
		{"cancel", func(h *Handle[int], ctx context.Context) error {
			return h.Cancel(ctx, Cancellation{Target: h.ID(), Reason: "stop"})
		}, TerminationCauseHostCancellation, testGrace},
		{"kill", func(h *Handle[int], ctx context.Context) error { return h.Kill(ctx, "stop") }, TerminationCauseKill, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				runtime := kernelRuntime(t, Config{})
				program := gracefulProgram(t, runtime, nil, func(_ context.Context, turn Turn) (Transition, error) {
					return Yield(turn.Messages.Len(), nil, kernelWait())
				})
				handle := must(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
				synctest.Wait()
				asked := time.Now()
				if err := test.end(handle, t.Context()); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if test.elapsed != 0 {
					stopping := inspectRoot(t, runtime, handle.ID())
					if stopping.Status != StatusWaiting || stopping.RequestedTermination.Cause() != test.cause || stopping.Termination.Valid() {
						t.Fatalf("a process cleaning up reports %+v", stopping)
					}
					if err := handle.Pause(t.Context(), "hold"); !errors.Is(err, ErrInvalidProcessControl) {
						t.Fatalf("a pause outlasted the grace: %v", err)
					}
					if _, quiesced, err := handle.TryQuiesce(t.Context(), must(runtime.Inspect(t.Context(), handle.ID())), "hold"); quiesced || err != nil {
						t.Fatalf("a tree that will still end was quiesced: %v", err)
					}
					time.Sleep(testGrace / 2)
					if err := test.end(handle, t.Context()); err != nil {
						t.Fatalf("a repeated request was rejected: %v", err)
					}
				}
				termination := must(handle.Await(t.Context())).Termination()
				if termination.Cause() != test.cause || termination.Reason() != "stop" || time.Since(asked) != test.elapsed {
					t.Fatalf("ended with %s after %v", termination.Cause(), time.Since(asked))
				}
			})
		})
	}
}

func TestGraceNeedsACommittedStepAndTerminateNeedsARequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runtime := kernelRuntime(t, Config{})
		started := make(chan struct{})
		blocked := gracefulProgram(t, runtime, nil, func(ctx context.Context, _ Turn) (Transition, error) {
			close(started)
			<-ctx.Done()
			return Transition{}, ctx.Err()
		})
		handle := must(runtime.Start(t.Context(), blocked, StartRequest[int]{ID: hostStartID()}))
		<-started
		asked := time.Now()
		if err := handle.Cancel(t.Context(), Cancellation{Target: handle.ID(), Reason: "stop"}); err != nil {
			t.Fatal(err)
		}
		if status := must(handle.Await(t.Context())).Termination().Status(); status != StatusCanceled || time.Since(asked) != 0 {
			t.Fatalf("a process without progress ended %s after %v", status, time.Since(asked))
		}
		unasked := gracefulProgram(t, runtime, nil, func(context.Context, Turn) (Transition, error) { return Terminate(0) })
		failure, failed := must(must(runtime.Start(t.Context(), unasked, StartRequest[int]{ID: hostStartID()})).Await(t.Context())).Termination().Failure()
		if !failed || failure.Classification() != ErrInvalidTransition.Classification() {
			t.Fatalf("a process terminated itself unasked: %+v", failure)
		}
		if _, err := runtime.Build().Bind[int, int](BindingConfig{Definition: &boundaryDefinition{descriptor: kernelDescriptor(t, "test.negative")}, TerminationGrace: -1}); !errors.Is(err, ErrInvalidProgram) {
			t.Fatalf("a negative grace was bound: %v", err)
		}
	})
}

func TestStepUnawareOfTheRequestNeitherDispatchesNorSuspends(t *testing.T) {
	for _, test := range []struct {
		name    string
		late    []Effect
		refused bool
	}{
		{"dispatch", []Effect{namedEffect("late", replaySameIdentity)}, true},
		{"wait", nil, false},
	} {
		t.Run(test.name, func(t *testing.T) { checkStepUnawareOfTheRequest(t, test.late, test.refused) })
	}
}

func checkStepUnawareOfTheRequest(t *testing.T, late []Effect, refused bool) {
	synctest.Test(t, func(t *testing.T) {
		stepping, release := make(chan struct{}), make(chan struct{})
		var dispatched []string
		var refusal Failure
		dispatcher := DispatcherFunc(func(_ context.Context, request EffectRequest, _ DeltaEmitter) (Settlement, error) {
			dispatched = append(dispatched, effectName(request))
			return NewSettlement(SettlementStatusSucceeded, nullPayload)
		})
		runtime := kernelRuntime(t, Config{})
		replaying := false
		program := gracefulProgram(t, runtime, dispatcher, func(_ context.Context, turn Turn) (Transition, error) {
			switch turn.Step {
			case 1:
				return Continue(0)
			case 2:
				if !replaying {
					close(stepping)
					<-release
				}
				if turn.RequestedTermination.Valid() {
					return Transition{}, errors.New("the running step was told about a later request")
				}
				return Yield(0, late, kernelWait())
			default:
				if turn.Messages.Len() != 0 {
					refusal, _ = turn.Messages.At(0).(Completion).Outcome.Failure()
				}
				return Terminate(turn.Messages.Len())
			}
		})
		handle := must(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
		<-stepping
		asked := time.Now()
		if err := handle.Cancel(t.Context(), Cancellation{Target: handle.ID(), Reason: "stop"}); err != nil {
			t.Fatal(err)
		}
		close(release)
		if status := must(handle.Await(t.Context())).Termination().Status(); status != StatusCanceled || time.Since(asked) != 0 {
			t.Fatalf("ended %s after %v", status, time.Since(asked))
		}
		if len(dispatched) != 0 || refused != (refusal.Classification() == failureDispatchCanceled) {
			t.Fatalf("dispatched %q, refused with %v", dispatched, refusal)
		}
		replaying = true
		if err := runtime.VerifyRecovery(t.Context(), program, must(runtime.History(t.Context(), handle.ID()))); err != nil {
			t.Fatalf("replay told the running step about a later request: %v", err)
		}
	})
}

func TestCleanupContinuesAfterRecovery(t *testing.T) {
	for _, interval := range []uint64{0, 1} {
		t.Run(map[uint64]string{0: "log", 1: "checkpoint"}[interval], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var dispatched []string
				crashed := make(chan struct{})
				dispatcher := DispatcherFunc(func(_ context.Context, request EffectRequest, _ DeltaEmitter) (Settlement, error) {
					dispatched = append(dispatched, effectName(request))
					<-crashed
					return NewSettlement(SettlementStatusSucceeded, nullPayload)
				})
				step := func(_ context.Context, turn Turn) (Transition, error) {
					switch {
					case turn.Step == 1:
						return Yield(0, []Effect{namedEffect("work", replaySameIdentity)})
					case turn.Messages.Len() == 0:
						return Yield(0, []Effect{namedEffect("cleanup", replaySameIdentity)})
					default:
						return Terminate(turn.Messages.Len())
					}
				}
				store := NewMemoryStore()
				first := kernelRuntime(t, Config{Store: store, CheckpointInterval: interval})
				handle := must(first.Start(t.Context(), gracefulProgram(t, first, dispatcher, step), StartRequest[int]{ID: hostStartID()}))
				synctest.Wait()
				if err := handle.Cancel(t.Context(), Cancellation{Target: handle.ID(), Reason: "stop"}); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if !slices.Equal(dispatched, []string{"work", "cleanup"}) {
					t.Fatalf("dispatched %q", dispatched)
				}
				survived := storeWith(t, must(first.History(t.Context(), handle.ID())))
				close(crashed)
				if err := first.Close(t.Context()); err != nil {
					t.Fatal(err)
				}
				time.Sleep(2 * testGrace)
				dispatched = nil
				second := kernelRuntime(t, Config{Store: survived})
				recovered := must(second.Recover(t.Context(), gracefulProgram(t, second, dispatcher, step), handle.ID()))
				termination := must(recovered.Await(t.Context())).Termination()
				if termination.Status() != StatusCanceled || termination.Reason() != "stop" || !slices.Equal(dispatched, []string{"cleanup"}) {
					t.Fatalf("recovery dispatched %q and ended with %+v", dispatched, termination)
				}
				if pending := inspectRoot(t, second, handle.ID()).PendingEffects; len(pending) != 1 || effectName(pending[0].Request) != "work" {
					t.Fatalf("the canceled dispatch lost its unknown outcome: %+v", pending)
				}
			})
		})
	}
}

func storeWith(t testing.TB, log Log) *MemoryStore {
	t.Helper()
	store := NewMemoryStore()
	if err := store.Append(t.Context(), must(NewBatch(log.Root, 0, 0, log.Entries[0].Record, log.Entries[1].Record))); err != nil {
		t.Fatal(err)
	}
	previous := log.Entries[1]
	for _, entry := range log.Entries[2:] {
		if err := store.Append(t.Context(), must(NewBatch(log.Root, previous.Epoch, previous.LSN, entry.Record))); err != nil {
			t.Fatal(err)
		}
		previous = entry
	}
	return store
}

func TestFinishedParentDrainsUntilItsGracefulChildHasCleanedUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := NewMemoryStore()
		bind := func(runtime *Runtime) Program[int, int] {
			child := gracefulProgram(t, runtime, nil, func(_ context.Context, turn Turn) (Transition, error) {
				if waiting, holds := holdUntilAsked(turn); holds {
					return waiting, nil
				}
				if turn.Step == 2 {
					return YieldUntil(turn.At.Add(testGrace/2), turn.Messages.Len(), nil)
				}
				return Terminate(turn.Messages.Len())
			})
			start := must(NewChildStartEffect(ChildSpec{Key: must(ParseChildKey("child")), Program: child.Ref(), Input: must(EncodePayload(0))}))
			return must(runtime.Build().Bind[int, int](BindingConfig{
				Children: []Program[Payload, Payload]{child.Erase()}, Revision: "parent",
				Definition: &boundaryDefinition{descriptor: kernelDescriptor(t, "test.parent"), step: func(_ context.Context, turn Turn) (Transition, error) {
					if turn.Step == 1 {
						return YieldUntil(turn.At.Add(time.Second), 0, []Effect{start})
					}
					return Complete(turn.Messages.Len(), must(EncodePayload(1)))
				}},
			}))
		}
		first := kernelRuntime(t, Config{Store: store, CheckpointInterval: 1})
		handle := must(first.Start(t.Context(), bind(first), StartRequest[int]{ID: hostStartID()}))
		time.Sleep(time.Second)
		synctest.Wait()
		if draining := inspectRoot(t, first, handle.ID()); draining.Status != StatusDraining {
			t.Fatalf("the parent is %s while its child cleans up", draining.Status)
		}
		if err := first.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		second := kernelRuntime(t, Config{Store: store})
		recovered := must(second.Recover(t.Context(), bind(second), handle.ID()))
		if output := must(must(recovered.Await(t.Context())).Output()); output != 1 {
			t.Fatalf("the parent's own outcome became %d", output)
		}
		for _, entry := range must(second.History(t.Context(), handle.ID())).Entries {
			if exited, ok := entry.Record.(Exited); ok && exited.Process != handle.ID() {
				if exited.Termination.Cause() != TerminationCauseParentCancellation {
					t.Fatalf("the child ended with %s", exited.Termination.Cause())
				}
				return
			}
		}
		t.Fatal("the child never exited")
	})
}

func TestRunReturnsAfterCleanup(t *testing.T) {
	for _, test := range []struct {
		name  string
		stop  func(context.Context) (context.Context, context.CancelFunc)
		cause error
		asked TerminationCause
	}{
		{"canceled", func(ctx context.Context) (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(ctx)
			time.AfterFunc(time.Second, cancel)
			return ctx, cancel
		}, context.Canceled, TerminationCauseHostCancellation},
		{"timed out", func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, time.Second)
		}, context.DeadlineExceeded, TerminationCauseHostDeadline},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cleaned := false
				dispatcher := DispatcherFunc(func(ctx context.Context, _ EffectRequest, _ DeltaEmitter) (Settlement, error) {
					if err := ctx.Err(); err != nil {
						return Settlement{}, err
					}
					cleaned = true
					return NewSettlement(SettlementStatusSucceeded, nullPayload)
				})
				runtime := kernelRuntime(t, Config{})
				program := gracefulProgram(t, runtime, dispatcher, func(_ context.Context, turn Turn) (Transition, error) {
					if waiting, holds := holdUntilAsked(turn); holds {
						return waiting, nil
					}
					if turn.Messages.Len() == 0 {
						return Yield(0, []Effect{namedEffect("cleanup", replayNever)})
					}
					return Terminate(turn.Messages.Len())
				})
				ctx, cancel := test.stop(t.Context())
				defer cancel()
				_, err := runtime.Run(ctx, program, 0)
				interrupted, ok := errors.AsType[*WriterError](err)
				if !errors.Is(err, test.cause) || !ok || !cleaned {
					t.Fatalf("Run returned %v with cleaned=%t", err, cleaned)
				}
				if root := inspectRoot(t, runtime, interrupted.Root()); root.Termination.Cause() != test.asked {
					t.Fatalf("the interrupted tree ended with %q", root.Termination.Cause())
				}
			})
		})
	}
}

func TestCheckpointRejectsContradictoryRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runtime := kernelRuntime(t, Config{CheckpointInterval: 1})
		program := gracefulProgram(t, runtime, nil, func(_ context.Context, turn Turn) (Transition, error) {
			if waiting, holds := holdUntilAsked(turn); holds {
				return waiting, nil
			}
			return YieldUntil(turn.At.Add(time.Hour), turn.Messages.Len(), nil)
		})
		handle := must(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
		synctest.Wait()
		if err := handle.Cancel(t.Context(), Cancellation{Target: handle.ID(), Reason: "stop"}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		log, _, err := runtime.store.load(t.Context(), handle.ID())
		if err != nil {
			t.Fatal(err)
		}
		captured := log.Entries[0].Record.(Checkpoint)
		if process := captured.Processes[0]; process.TerminationRequest.Step != 2 || process.WakeAt.IsZero() || !captured.valid() {
			t.Fatalf("the checkpoint is not one of a process cleaning up: %+v", process)
		}
		unasked := must(ParseProcessID("unasked"))
		for name, contradict := range map[string]func(*ProcessCheckpoint){
			"alarm of an awake process":     func(p *ProcessCheckpoint) { p.Yielded = false },
			"paused":                        func(p *ProcessCheckpoint) { p.Paused = true },
			"asleep without having seen it": func(p *ProcessCheckpoint) { p.TerminationRequest.Step = 0 },
			"seen by a later step":          func(p *ProcessCheckpoint) { p.TerminationRequest.Step = 3 },
			"request to complete": func(p *ProcessCheckpoint) {
				p.TerminationRequest.Termination = Termination{output: must(EncodePayload(1))}
			},
			"request to be killed": func(p *ProcessCheckpoint) {
				p.TerminationRequest.Termination = Termination{cause: TerminationCauseKill, reason: "stop"}
			},
			"program without a grace": func(p *ProcessCheckpoint) {
				declaration := p.Started.Program.declaration
				declaration.Graceful = false
				p.Started.Program = must(newProgramRef(declaration))
			},
			"deadline of a child": func(p *ProcessCheckpoint) {
				p.Started.Process, p.Started.Limits, p.Started.Deadline = must(unasked.Child(must(ParseChildKey("child")))), TreeLimits{}, p.Started.At
			},
		} {
			process := captured.Processes[0]
			contradict(&process)
			if process.valid(0, captured.Processes[0].Started.Limits) {
				t.Errorf("%s: a contradictory checkpoint was admitted", name)
			}
		}
	})
}
