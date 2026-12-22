package run

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestAStepCannotNameAClaimedChild(t *testing.T) {
	log := integrityInitialLog(t)
	root := log.Entries[0].Record.(Started)
	key := controlValue(ParseChildKey("child"))
	child := controlValue(log.Root.Child(key))
	start := controlValue(NewChildStartEffect(ChildSpec{Key: key, ProgramRef: root.Program, Input: root.Input}))
	stepped := func(step uint64, delivered uint32, transition Transition) Stepped {
		return Stepped{Process: log.Root, Step: step, Delivered: delivered, Transition: transition, At: root.At}
	}
	again := controlValue(Yield(0, []Effect{start}))
	pending := integrityAppend(log, stepped(1, 0, controlValue(Continue(0, start))))
	live := integrityAppend(pending, Spawned{Process: child, Program: root.Program, Position: EffectPosition{Step: 1}, At: root.At})
	exited := integrityAppend(live,
		Stepped{Process: child, Step: 1, Transition: controlValue(Complete(0, root.Input)), At: root.At},
		Exited{Process: child, Termination: Termination{output: root.Input}, At: root.At})
	failure := NewFailureClassification(FailureKindExternal, "test.rejected").Failure("child rejected")
	rejected := integrityAppend(pending, EffectSettled{ID: EffectID{Process: log.Root, Step: 1}, Outcome: controlValue(NewFailedSettlement(failure, Payload{})), At: root.At})
	consume := stepped(2, 1, controlValue(Continue(1)))
	for name, claimed := range map[string]Log{
		"twice in one Step": integrityAppend(log, stepped(1, 0, controlValue(Yield(0, []Effect{start, start})))),
		"pending":           integrityAppend(pending, stepped(2, 0, again)),
		"live":              integrityAppend(live, stepped(2, 0, again)),
		"unread exit":       integrityAppend(exited, stepped(2, 1, again)),
		"reaped":            integrityAppend(exited, consume, stepped(3, 0, again)),
		"unread rejection":  integrityAppend(rejected, stepped(2, 1, again)),
	} {
		if err := claimed.Validate(); !errors.Is(err, ErrInvalidTransition) {
			t.Errorf("%s: a claimed child was named again: %v", name, err)
		}
	}
	state := controlValue(rejected.fold(nil))
	if inbox := state.rootProcess.inbox(); inbox.Len() != 1 || inbox.At(0) != (Rejection{Child: child, Failure: failure}) {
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
			key, root := controlValue(ParseChildKey("child")), controlValue(ParseProcessID("controls"))
			input := controlValue(EncodePayload(0))
			start := controlValue(NewChildStartEffect(ChildSpec{Key: key, ProgramRef: leaf.ProgramRef(), Input: input}))
			stop := controlValue(NewChildCancelEffect(controlValue(root.Child(key)), "no longer needed"))
			program := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{
				Definition: &boundaryDefinition{descriptor: kernelDescriptor(t, "test.controls"), step: func(_ context.Context, turn Turn) (Transition, error) {
					if turn.Messages.Len() < 2 {
						return Yield(0, nil)
					}
					return Complete(2, input)
				}},
				Children: []Program[Payload, Payload]{leaf.Erase()}, Revision: "one",
			}))
			at := recordedNow()
			batch := controlValue(NewBatch(root, 0, 0,
				Started{Process: root, Program: program.ProgramRef(), Input: input, Limits: DefaultTreeLimits(), At: at}, Activated{},
				Stepped{Process: root, Step: 1, Transition: controlValue(Yield(0, []Effect{start, stop})), At: at},
				Checkpoint{Processes: []ProcessCheckpoint{{
					Started: Started{Process: root, Program: program.ProgramRef(), Input: input, Limits: DefaultTreeLimits(), At: at},
					State:   controlValue(NewExecutionState("test.boundary", 0)), Progress: ProcessProgress{CommittedSteps: 1}, Yielded: true,
					Pending: []PendingCheckpoint{{Position: EffectPosition{Step: 1}, Effect: start}, {Position: EffectPosition{Step: 1, Index: 1}, Effect: stop}},
				}}},
			))
			if err := store.Append(ctx, batch); err != nil {
				t.Fatal(err)
			}
			result := controlValue(controlValue(runtime.Recover(ctx, program, root)).Await(ctx))
			if result.Termination().Status() != StatusCompleted {
				t.Fatalf("parent ended with %v", result.Termination())
			}
			var kinds []RecordKind
			for _, entry := range controlValue(runtime.History(ctx, root)).Entries[5:] {
				kinds = append(kinds, entry.Record.recordKind())
			}
			if len(kinds) < len(test.want) || !slices.Equal(kinds[:len(test.want)], test.want) {
				t.Fatalf("recovered records %v, want them to begin with %v", kinds, test.want)
			}
		})
	}
}
