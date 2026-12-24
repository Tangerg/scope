package run

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
)

func TestAStepCannotNameAClaimedChild(t *testing.T) {
	log := integrityInitialLog(t)
	root := log.Entries[0].Record.(Started)
	key := must(ParseChildKey("child"))
	child := must(log.Root.Child(key))
	start := must(NewChildStartEffect(ChildSpec{Key: key, Program: root.Program, Input: root.Input}))
	stepped := func(step uint64, messages int, transition Transition) Stepped {
		return Stepped{Process: log.Root, Step: step, Messages: messages, Transition: transition, At: root.At}
	}
	again := must(Yield([]Effect{start}))
	pending := integrityAppend(log, stepped(1, 0, must(Continue(start))))
	live := integrityAppend(pending, Spawned{Process: child, Program: root.Program, Position: EffectPosition{Step: 1}, At: root.At})
	exited := integrityAppend(live,
		Stepped{Process: child, Step: 1, Transition: must(Complete(root.Input)), At: root.At},
		Exited{Process: child, Termination: Termination{output: root.Input}, At: root.At})
	failure := NewFailureClassification(FailureKindExternal, "test.rejected").Failure("child rejected")
	rejected := integrityAppend(pending, EffectSettled{ID: EffectID{Process: log.Root, Step: 1}, Outcome: must(NewFailedSettlement(failure, Payload{})), At: root.At})
	consume := stepped(2, 1, must(Continue()))
	for name, claimed := range map[string]Log{
		"twice in one Step": integrityAppend(log, stepped(1, 0, must(Yield([]Effect{start, start})))),
		"pending":           integrityAppend(pending, stepped(2, 0, again)),
		"live":              integrityAppend(live, stepped(2, 0, again)),
		"unread exit":       integrityAppend(exited, stepped(2, 0, again)),
		"reaped":            integrityAppend(exited, consume, stepped(3, 0, again)),
		"unread rejection":  integrityAppend(rejected, stepped(2, 0, again)),
	} {
		if err := claimed.Validate(); !errors.Is(err, ErrInvalidTransition) {
			t.Errorf("%s: a claimed child was named again: %v", name, err)
		}
	}
	state := must(rejected.fold(nil))
	if inbox := state.rootProcess.inbox.messages; len(inbox) != 1 || inbox[0] != (StartRejection{Child: child, Failure: failure}) {
		t.Fatalf("a rejected start did not name its child: %+v", inbox)
	}
	if err := integrityAppend(rejected, consume, stepped(3, 0, again)).Validate(); err != nil {
		t.Fatalf("a consumed rejection still claims its child: %v", err)
	}
}

func TestRecoveryAppliesAControlOnlyAfterItsChildStarts(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	denied := errors.New("denied")
	for _, test := range []struct {
		name  string
		admit error
		want  []RecordKind
	}{
		{"started", nil, []RecordKind{RecordKindSpawned, RecordKindChildCanceled}},
		{"rejected", denied, []RecordKind{RecordKindEffectSettled, RecordKindEffectSettled}},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := NewMemoryStore()
			runtime := kernelRuntime(t, Config{Store: store, ProcessAdmitter: ProcessAdmitterFunc(func(_ context.Context, admission ProcessAdmission) error {
				if admission.ProcessID().IsRoot() {
					return nil
				}
				return test.admit
			})})
			leaf := treeFixtureProgram(t, runtime, 0, false, false, Budget{})
			key, root := must(ParseChildKey("child")), must(ParseProcessID("controls"))
			input := must(EncodePayload(0))
			start := must(NewChildStartEffect(ChildSpec{Key: key, Program: leaf.Ref(), Input: input}))
			stop := must(NewChildCancelEffect(must(root.Child(key)), "no longer needed"))
			program := must(runtime.Build().Bind[int, int](BindingConfig{
				Definition: &boundaryDefinition{descriptor: kernelDescriptor(t, "test.controls"), step: func(_ context.Context, turn Turn) (Transition, error) {
					if len(turn.Inbox.Messages()) < 2 {
						return Yield(nil)
					}
					return Complete(input)
				}},
				Children: []Program[Payload, Payload]{leaf.Erase()}, Revision: "one",
			}))
			at := recordedNow()
			batch := must(NewBatch(root, 0, 0,
				Started{Process: root, Program: program.Ref(), Input: input, Limits: DefaultTreeLimits(), At: at}, newActivation(),
				Stepped{Process: root, Step: 1, Transition: must(Yield([]Effect{start, stop})), At: at},
				Checkpoint{StartedProcesses: 1, Processes: []ProcessCheckpoint{{
					Started: Started{Process: root, Program: program.Ref(), Input: input, Limits: DefaultTreeLimits(), At: at},
					State:   must(NewExecutionState("test.boundary", 0)), Progress: ProcessProgress{CommittedSteps: 1}, Yielded: true,
					Pending: []EffectCheckpoint{{Position: EffectPosition{Step: 1}, Effect: start}, {Position: EffectPosition{Step: 1, Index: 1}, Effect: stop}},
				}}},
			))
			if err := store.Append(ctx, batch); err != nil {
				t.Fatal(err)
			}
			result := must(must(runtime.Recover(ctx, program, root)).Await(ctx))
			if result.Termination().Status() != StatusCompleted {
				t.Fatalf("parent ended with %v", result.Termination())
			}
			var kinds []RecordKind
			for _, entry := range must(runtime.History(ctx, root)).Entries[5:] {
				kinds = append(kinds, entry.Record.recordKind())
			}
			if len(kinds) < len(test.want) || !slices.Equal(kinds[:len(test.want)], test.want) {
				t.Fatalf("recovered records %v, want them to begin with %v", kinds, test.want)
			}
		})
	}
}

func TestTheStepThatLearnsHowAChildEndedHasItsCancellationReceipt(t *testing.T) {
	key := must(ParseChildKey("child"))
	for name, test := range map[string]struct {
		denied, exited bool
		answer         string
	}{
		"start undecided": {answer: "canceled"},
		"start rejected":  {denied: true, answer: "rejected"},
		"already exited":  {exited: true, answer: "completed"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				runtime := kernelRuntime(t, Config{ProcessAdmitter: ProcessAdmitterFunc(func(_ context.Context, admission ProcessAdmission) error {
					if test.denied && !admission.ProcessID().IsRoot() {
						return errors.New("denied")
					}
					return nil
				})})
				child := treeFixtureProgram(t, runtime, 0, !test.exited, false, Budget{}).Erase()
				start := must(NewChildStartEffect(ChildSpec{Key: key, Program: child.Ref(), Input: must(EncodePayload(0))}))
				finished := make(chan struct{})
				var receipts int
				var answer string
				parent := must(runtime.Build().Bind[int, int](BindingConfig{
					Children: []Program[Payload, Payload]{child},
					Definition: &boundaryDefinition{descriptor: kernelDescriptor(t, "test.canceling"), step: func(_ context.Context, turn Turn) (Transition, error) {
						for _, message := range turn.Inbox.Messages() {
							switch value := message.(type) {
							case Completion:
								receipts++
							case Exit:
								answer = value.Termination.Status().String()
							case StartRejection:
								answer = "rejected"
							}
						}
						cancel := must(NewChildCancelEffect(must(turn.Process.Child(key)), "no longer needed"))
						switch {
						case answer != "":
							return Complete(must(EncodePayload(receipts)))
						case turn.Step == 1 && test.exited:
							return Continue(start)
						case turn.Step == 1:
							return Yield([]Effect{start, cancel})
						case turn.Step == 2 && test.exited:
							<-finished
							return Yield([]Effect{cancel})
						default:
							return Yield(nil)
						}
					}}, Revision: "canceling",
				}))
				handle := must(runtime.Start(t.Context(), parent, StartRequest[int]{ID: hostStartID()}))
				synctest.Wait()
				close(finished)
				if output := must(must(handle.Await(t.Context())).Output()); output != 1 || answer != test.answer {
					t.Fatalf("a %s child was learned of with %d receipts", answer, output)
				}
			})
		})
	}
}
