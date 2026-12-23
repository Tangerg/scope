package run

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

func TestExhaustedWorkBudgetsFailBeforeDispatch(t *testing.T) {
	for _, test := range []struct {
		name   string
		budget Budget
	}{
		{"steps", Budget{Steps: NewQuota(0)}},
		{"effects", Budget{Effects: NewQuota(0)}},
		{"messages", Budget{Messages: NewQuota(0)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			runtime := kernelRuntime(t, Config{Budget: test.budget})
			definition := &boundaryDefinition{descriptor: kernelDescriptor(t, "test.budget"), step: func(context.Context, Turn) (Transition, error) {
				return Yield([]Effect{must(NewDispatcherEffect(must(ParsePayload(json.RawMessage(`0`))), replayNever))})
			}}
			var calls atomic.Int32
			dispatcher := DispatcherFunc(func(context.Context, EffectRequest, DeltaEmitter) (Settlement, error) {
				calls.Add(1)
				return NewSettlement(SettlementStatusSucceeded, must(ParsePayload(json.RawMessage(`0`))))
			})
			program := must(runtime.Build().Bind[int, int](BindingConfig{Definition: definition, Dispatcher: dispatcher, Revision: "one"}))
			handle := must(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
			result := must(handle.Await(t.Context()))
			failure, ok := result.Termination().Failure()
			if !ok || failure.Kind() != FailureKindExecution || failure.Code() != "runtime.resource.limit_exceeded" || calls.Load() != 0 || result.Usage().PreparedEffects != 0 {
				t.Fatalf("quota became a partial dispatch: failure=%+v calls=%d usage=%+v", failure, calls.Load(), result.Usage())
			}
		})
	}
}

func TestExternalSignalCannotConsumeAReservedCompletionSlot(t *testing.T) {
	runtime := kernelRuntime(t, Config{Budget: Budget{Messages: NewQuota(1)}, TreeLimits: TreeLimits{MaxPendingMessages: 1}})
	release := make(chan struct{})
	definition := &boundaryDefinition{descriptor: kernelDescriptor(t, "test.reservation"), step: func(_ context.Context, turn Turn) (Transition, error) {
		if turn.Step == 1 {
			return Yield([]Effect{must(NewDispatcherEffect(must(ParsePayload(json.RawMessage(`0`))), replayNever))})
		}
		return Complete(must(EncodePayload(1)))
	}}
	dispatcher := DispatcherFunc(func(ctx context.Context, _ EffectRequest, _ DeltaEmitter) (Settlement, error) {
		select {
		case <-release:
			return NewSettlement(SettlementStatusSucceeded, must(ParsePayload(json.RawMessage(`0`))))
		case <-ctx.Done():
			return Settlement{}, ctx.Err()
		}
	})
	program := must(runtime.Build().Bind[int, int](BindingConfig{Definition: definition, Dispatcher: dispatcher, Revision: "one"}))
	handle := must(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	waitForKernelStep(t, ctx, handle, 1)
	view := must(runtime.Inspect(ctx, handle.ID()))
	before := view.Head
	if accepted, err := handle.DeliverSignals(ctx, must(NewSignal(SignalConfig{ID: must(ParseSignalID("extra")), Payload: must(EncodePayload(2))}))); accepted || !errors.Is(err, ErrResourceLimitExceeded) {
		t.Fatalf("reserved slot was stolen: accepted=%t error=%v", accepted, err)
	}
	if after := must(runtime.Inspect(ctx, handle.ID())); after.Head != before {
		t.Fatal("rejected input advanced the durable log")
	}
	close(release)
	result := must(handle.Await(ctx))
	if output, err := result.Output(); err != nil || output != 1 || result.Usage().AcceptedMessages != 1 {
		t.Fatalf("admitted effect could not finish: output=%d error=%v usage=%+v", output, err, result.Usage())
	}
}

func TestQueuedSignalsNeitherFailAStepNorKeepAnAnswerOut(t *testing.T) {
	log := integrityInitialLog(t)
	started := log.Entries[0].Record.(Started)
	started.Limits.MaxPendingMessages = 1
	log.Entries[0].Record = started
	first, second := kernelWait(), kernelWait()
	second.Key = must(ParseWaitKey("second"))
	admitted := func(signal Signal) SignalAdmitted {
		return SignalAdmitted{Process: log.Root, Signal: signal, At: started.At}
	}
	answer := func(wait Wait) SignalAdmitted {
		return admitted(must(answerSignal(wait.Key, must(EncodePayload(42)))))
	}
	full := integrityAppend(log, Stepped{Process: log.Root, Step: 1, Transition: must(Yield(nil, first)), At: started.At},
		admitted(inputSignal("queued", started.Input)))
	if err := integrityAppend(full, admitted(inputSignal("extra", started.Input))).Validate(); !errors.Is(err, ErrResourceLimitExceeded) {
		t.Fatalf("the queue has no bound: %v", err)
	}
	working := integrityAppend(full, answer(first), Stepped{Process: log.Root, Step: 2, Messages: 1, Signals: 1,
		Transition: must(Yield([]Effect{must(NewDispatcherEffect(started.Input, replayNever))}, second)), At: started.At})
	if err := working.Validate(); err != nil {
		t.Fatalf("a full queue kept an answer out or failed a Step: %v", err)
	}
	if err := integrityAppend(working, answer(second)).Validate(); !errors.Is(err, ErrResourceLimitExceeded) {
		t.Fatalf("an answer took the slot an Effect reserved: %v", err)
	}
}

func TestInitialBatchUsesTheLimitsDeclaredByItsRoot(t *testing.T) {
	initial := integrityInitialLog(t)
	started := initial.Entries[0].Record.(Started)
	started.Limits.MaxRecordBytes = NewQuota(1)
	for _, next := range []Record{initial.Entries[1].Record, nil} {
		batch, err := NewBatch(initial.Root, 0, 0, started, next)
		if !errors.Is(err, ErrResourceLimitExceeded) || batch.Valid() {
			t.Fatalf("initial batch bypassed its record size limit: %v", err)
		}
	}
}

func TestOversizedStartNeverReachesTheStore(t *testing.T) {
	store := NewMemoryStore()
	runtime := kernelRuntime(t, Config{Store: store, TreeLimits: TreeLimits{MaxRecordBytes: NewQuota(1)}})
	program := treeFixtureProgram(t, runtime, 0, false, false, Budget{})
	id := hostStartID()
	if _, err := runtime.Start(t.Context(), program, StartRequest[int]{ID: id}); !errors.Is(err, ErrResourceLimitExceeded) {
		t.Fatalf("oversized start: %v", err)
	}
	if _, found, err := store.Load(t.Context(), id.Root()); err != nil || found {
		t.Fatalf("oversized start advanced the log: found=%v err=%v", found, err)
	}
}

func TestCheckpointByteBoundStopsTheWriterWithoutInventingProgress(t *testing.T) {
	store := NewMemoryStore()
	runtime := kernelRuntime(t, Config{Store: store, CheckpointInterval: 1, TreeLimits: TreeLimits{MaxCheckpointBytes: NewQuota(1)}})
	program := treeFixtureProgram(t, runtime, 0, true, false, Budget{})
	handle := must(runtime.Start(t.Context(), program, StartRequest[int]{ID: hostStartID()}))
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	_, err := handle.Await(ctx)
	if !errors.Is(err, ErrResourceLimitExceeded) {
		t.Fatalf("oversized checkpoint error=%v", err)
	}
	log, _, err := store.Load(ctx, handle.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, found := log.Entries[0].Record.(Checkpoint); found {
		t.Fatal("oversized checkpoint reached storage")
	}
	if err := log.Validate(); err != nil {
		t.Fatalf("checkpoint rejection damaged acknowledged progress: %v", err)
	}
	if log.Head() != 3 {
		t.Fatalf("checkpoint rejection wrote extra progress: head=%d", log.Head())
	}
}

func TestChildAdmissionCannotCreateWorkAuthority(t *testing.T) {
	read := must(ParseCapability("resource.read"))
	for _, test := range []struct {
		name         string
		parentBudget Budget
		childBudget  Budget
		parentGrants CapabilitySet
		childGrants  CapabilitySet
		limits       TreeLimits
		admitted     bool
	}{
		{"finite grant", Budget{Steps: NewQuota(10), Effects: NewQuota(10), Messages: NewQuota(10)}, Budget{Steps: NewQuota(1), Effects: NewQuota(0), Messages: NewQuota(0)}, must(NewCapabilitySet(read)), must(NewCapabilitySet(read)), TreeLimits{}, true},
		{"unlimited child under finite parent", Budget{Steps: NewQuota(10)}, Budget{}, CapabilitySet{}, CapabilitySet{}, TreeLimits{}, false},
		{"steps already spent by parent", Budget{Steps: NewQuota(4)}, Budget{Steps: NewQuota(4)}, CapabilitySet{}, CapabilitySet{}, TreeLimits{}, false},
		{"effects already spent by parent", Budget{Effects: NewQuota(3)}, Budget{Effects: NewQuota(3)}, CapabilitySet{}, CapabilitySet{}, TreeLimits{}, false},
		{"messages reserved for completion and exit", Budget{Messages: NewQuota(4)}, Budget{Messages: NewQuota(4)}, CapabilitySet{}, CapabilitySet{}, TreeLimits{}, false},
		{"capability escalation", Budget{}, Budget{}, CapabilitySet{}, must(NewCapabilitySet(read)), TreeLimits{}, false},
		{"parent disallows children", Budget{}, Budget{}, CapabilitySet{}, CapabilitySet{}, TreeLimits{MaxChildren: NewQuota(0)}, false},
		{"tree contains only root", Budget{}, Budget{}, CapabilitySet{}, CapabilitySet{}, TreeLimits{MaxTreeProcesses: NewQuota(1)}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := NewMemoryStore()
			admissions := make(chan ProcessAdmission, 2)
			var child Program[int, int]
			runtime := kernelRuntime(t, Config{Store: store, Budget: test.parentBudget, Capabilities: test.parentGrants, TreeLimits: test.limits,
				ProgramResolver: recoveryResolver(func(reference ProgramRef) (Program[Payload, Payload], error) {
					if reference != child.Ref() {
						return Program[Payload, Payload]{}, ErrInvalidProgram
					}
					return child.Erase(), nil
				}), ProcessAdmitter: ProcessAdmitterFunc(func(_ context.Context, admission ProcessAdmission) error {
					admissions <- admission
					return nil
				}),
			})
			child = treeFixtureProgram(t, runtime, 0, false, false, Budget{})
			spec := ChildSpec{Key: must(ParseChildKey("grant")), Program: child.Ref(), Input: must(EncodePayload(0)), Budget: test.childBudget, Capabilities: test.childGrants}
			definition := &boundaryDefinition{descriptor: kernelDescriptor(t, "test.grant"), step: func(_ context.Context, turn Turn) (Transition, error) {
				if turn.Step == 1 {
					return Yield([]Effect{must(NewChildStartEffect(spec))})
				}
				admitted := 0
				if _, started := turn.Inbox.Messages()[0].(Exit); started {
					admitted = 1
				}
				return Complete(must(EncodePayload(admitted)))
			}}
			program := must(runtime.Build().Bind[int, int](BindingConfig{Definition: definition, Configuration: spec, Revision: "one"}))
			id := hostStartID()
			handle := must(runtime.Start(t.Context(), program, StartRequest[int]{ID: id}))
			result := must(handle.Await(t.Context()))
			output := must(result.Output())
			if (output == 1) != test.admitted {
				t.Fatalf("child admitted=%t want=%t", output == 1, test.admitted)
			}
			root := <-admissions
			start, isRoot := root.StartID()
			if !isRoot || start != id || root.ProgramRef() != program.Ref() || root.Descriptor().Digest() != program.Descriptor().Digest() || root.Budget() != test.parentBudget || !root.Capabilities().Allows(test.parentGrants) {
				t.Fatal("host admission did not receive the root's exact declaration")
			}
			if test.admitted {
				admitted := <-admissions
				if _, isRoot := admitted.StartID(); isRoot || admitted.ProgramRef() != child.Ref() || admitted.Budget() != spec.Budget || !admitted.Capabilities().Allows(spec.Capabilities) {
					t.Fatal("child acquired another grant or root identity")
				}
			} else if len(admissions) != 0 {
				t.Fatal("an unfunded child reached the host admission boundary")
			}
			log, _, err := store.Load(t.Context(), handle.ID())
			if err != nil || log.Validate() != nil {
				t.Fatalf("grant decision did not produce a valid durable history: %v", err)
			}
		})
	}
}

func TestQueuedStartsStayBoundToTheirGrantsWhileAdmissionIsRunning(t *testing.T) {
	for _, cancelParent := range []bool{false, true} {
		name := "parent spends during admission"
		if cancelParent {
			name = "cancel with a sibling queued"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
				defer cancel()
				first := must(ParseChildKey("first"))
				second := must(ParseChildKey("second"))
				entered, release := make(chan struct{}), make(chan struct{})
				var callbacks atomic.Int32
				runtime := kernelRuntime(t, Config{
					Budget: Budget{Messages: NewQuota(4)},
					ProcessAdmitter: ProcessAdmitterFunc(func(ctx context.Context, admission ProcessAdmission) error {
						key, child := admission.ProcessID().Key()
						if !child {
							return nil
						}
						callbacks.Add(1)
						if key == first {
							close(entered)
							select {
							case <-ctx.Done():
								return ctx.Err()
							case <-release:
							}
						}
						return nil
					}),
				})
				leaf := treeFixtureProgram(t, runtime, 0, false, false, Budget{})
				start := func(key ChildKey, messages uint64) Effect {
					return must(NewChildStartEffect(ChildSpec{
						Key: key, Program: leaf.Ref(), Input: must(EncodePayload(0)),
						Budget: Budget{Messages: NewQuota(messages)},
					}))
				}
				wait := kernelWait()
				initial := must(Yield([]Effect{start(first, 2), start(second, 0)}, wait))
				parent := &boundaryDefinition{descriptor: kernelDescriptor(t, "test.queued_starts"), step: func(_ context.Context, turn Turn) (Transition, error) {
					if turn.Step == 1 {
						return initial, nil
					}
					return Complete(must(EncodePayload(len(turn.Inbox.Messages()))))
				}}
				program := must(runtime.Build().Bind[int, int](BindingConfig{
					Definition: parent, Revision: "one", Children: []Program[Payload, Payload]{leaf.Erase()},
				}))
				handle := must(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
				<-entered
				synctest.Wait()
				if callbacks.Load() != 1 {
					t.Fatal("started another admission before resolving the first grant")
				}
				if cancelParent {
					if err := handle.Cancel(ctx, Cancellation{Target: handle.ID(), Reason: "stop"}); err != nil {
						t.Fatal(err)
					}
				} else {
					if err := handle.Pause(ctx, "hold deliveries"); err != nil {
						t.Fatal(err)
					}
					if err := handle.Answer(ctx, wait.Key.ID(handle.ID()), 42); err != nil {
						t.Fatal(err)
					}
					close(release)
					synctest.Wait()
					if err := handle.Resume(ctx); err != nil {
						t.Fatal(err)
					}
				}
				result := must(handle.Await(ctx))
				log := must(runtime.History(ctx, handle.ID()))
				if err := runtime.VerifyRecovery(ctx, program, log); err != nil {
					t.Fatal(err)
				}
				var rejected []uint32
				var children []Spawned
				for _, entry := range log.Entries {
					switch record := entry.Record.(type) {
					case Spawned:
						children = append(children, record)
					case EffectSettled:
						if record.Outcome.Status() == SettlementStatusFailed {
							rejected = append(rejected, record.ID.Index)
						}
					}
				}
				if cancelParent {
					if callbacks.Load() != 1 || len(children) != 0 || !slices.Equal(rejected, []uint32{0, 1}) || result.Termination().Status() != StatusCanceled {
						t.Fatalf("canceled starts: callbacks=%d children=%v rejected=%v result=%v", callbacks.Load(), children, rejected, result.Termination())
					}
					return
				}
				if callbacks.Load() != 2 || len(children) != 1 || children[0].Position.Index != 1 || children[0].Process != must(handle.ID().Child(second)) || !slices.Equal(rejected, []uint32{0}) {
					t.Fatalf("grant reassigned: callbacks=%d children=%v rejected=%v", callbacks.Load(), children, rejected)
				}
				if got := must(result.Output()); got != 3 || result.Usage().AcceptedMessages != 3 {
					t.Fatalf("delivered %d, usage %+v", got, result.Usage())
				}
			})
		})
	}
}

func TestARecordOverItsLimitStaysWithTheProcessThatProducedIt(t *testing.T) {
	oversized := must(EncodePayload(strings.Repeat("x", 8<<10)))
	succeeded := func(payload Payload) Settlement {
		return must(NewSettlement(SettlementStatusSucceeded, payload))
	}
	runtime := kernelRuntime(t, Config{TreeLimits: TreeLimits{MaxRecordBytes: NewQuota(4 << 10)}})
	call := func(name string, effect Payload, outcome Settlement) Program[int, int] {
		request := must(NewDispatcherEffect(effect, replaySameIdentity))
		return must(runtime.Build().Bind[int, int](BindingConfig{
			Definition: &boundaryDefinition{descriptor: kernelDescriptor(t, name), step: func(_ context.Context, turn Turn) (Transition, error) {
				if turn.Step == 1 {
					return Yield([]Effect{request})
				}
				return Complete(must(EncodePayload(7)))
			}},
			Dispatcher: DispatcherFunc(func(context.Context, EffectRequest, DeltaEmitter) (Settlement, error) { return outcome, nil }),
			Revision:   "one",
		}))
	}
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()

	t.Run("step", func(t *testing.T) {
		child := call("test.oversized_step", oversized, succeeded(nullPayload))
		parent := treeFixtureParent(t, runtime, false, Budget{}, child.Erase())
		handle := must(runtime.Start(ctx, parent, StartRequest[int]{ID: hostStartID()}))
		if exits := must(must(handle.Await(ctx)).Output()); exits != 1 {
			t.Fatalf("the parent saw %d exits", exits)
		}
		id := must(handle.ID().Child(must(ParseChildKey("child-0"))))
		for _, entry := range must(runtime.History(ctx, handle.ID())).Entries {
			if exited, ok := entry.Record.(Exited); ok && exited.Process == id {
				if failure, _ := exited.Termination.Failure(); failure.Classification() != ErrResourceLimitExceeded.Classification() {
					t.Fatalf("child ended with %+v", exited.Termination)
				}
			}
		}
	})
	t.Run("settlement", func(t *testing.T) {
		handle := must(runtime.Start(ctx, call("test.oversized_settlement", nullPayload, succeeded(oversized)), StartRequest[int]{ID: hostStartID()}))
		effect := lifecycleUnknown(t, ctx, handle)
		process, _ := must(runtime.Inspect(ctx, handle.ID())).Process(handle.ID())
		if failure, _ := process.PendingEffects[0].Outcome.Interruption(); failure.Classification() != ErrResourceLimitExceeded.Classification() {
			t.Fatalf("an oversized outcome was interrupted by %+v", failure)
		}
		if err := handle.ReplayUnknownEffect(ctx, effect); !errors.Is(err, ErrEffectOutcomeUnknown) {
			t.Fatalf("replayed the same oversized outcome: %v", err)
		}
		if err := handle.ResolveUnknownEffect(ctx, effect, succeeded(oversized)); !errors.Is(err, ErrResourceLimitExceeded) {
			t.Fatalf("resolved with an oversized outcome: %v", err)
		}
		if err := handle.ResolveUnknownEffect(ctx, effect, succeeded(nullPayload)); err != nil {
			t.Fatal(err)
		}
		if output := must(must(handle.Await(ctx)).Output()); output != 7 {
			t.Fatalf("output = %d", output)
		}
	})
}
