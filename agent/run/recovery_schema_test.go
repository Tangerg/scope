package run

import (
	"context"
	"testing"
	"time"

	"github.com/Tangerg/scope/jsonschema"
)

func TestRecoveryAdmitsSignalsThroughTheirOwnContract(t *testing.T) {
	for _, checkpointed := range []bool{false, true} {
		name := "log replay"
		if checkpointed {
			name = "checkpoint"
		}
		t.Run(name, func(t *testing.T) {
			for _, addressed := range []bool{false, true} {
				name := "unaddressed signal"
				if addressed {
					name = "wait answer"
				}
				t.Run(name, func(t *testing.T) {
					store := NewMemoryStore()
					runtime := kernelRuntime(t, Config{Store: store})
					schema := must(jsonschema.For[int]())
					descriptor := must(NewDescriptor(DescriptorConfig{
						Name: "test.signal_recovery_contract", Description: "Restore signals using their declared admission contract.",
						InputSchema: schema, OutputSchema: schema, SignalSchema: must(jsonschema.For[string]()),
					}))
					waiting := must(Yield(nil, kernelWait()))
					definition := &boundaryDefinition{descriptor: descriptor, step: func(_ context.Context, turn Turn) (Transition, error) {
						if turn.Inbox.empty() {
							return waiting, nil
						}
						return Complete(must(EncodePayload(42)))
					}}
					program := must(runtime.Build().Bind[int, int](BindingConfig{Definition: definition, Revision: "one"}))
					root := must(ParseProcessID("signal-recovery-contract"))
					started := Started{Process: root, Program: program.Ref(), Input: must(EncodePayload(0)), Limits: DefaultTreeLimits(), At: time.Unix(1, 0).UTC()}
					signal := must(NewSignal(SignalConfig{ID: must(ParseSignalID("accepted")), Payload: must(EncodePayload("continue"))}))
					waits := []WaitCheckpoint{{Wait: kernelWait(), Pending: true}}
					if addressed {
						signal = must(NewSignal(SignalConfig{ID: signal.ID(), Wait: kernelWait().Key, Payload: must(EncodePayload(42))}))
						waits[0].Pending = false
					}
					records := []Record{started, newActivation(), Stepped{Process: root, Step: 1, Transition: waiting, At: recordedNow()}, SignalAdmitted{Process: root, Signal: signal, At: started.At}}
					if checkpointed {
						records = append(records, Checkpoint{StartedProcesses: 1, Processes: []ProcessCheckpoint{{
							Started: started, State: must(NewExecutionState("test.boundary", 0)), Inbox: must(NewInbox(signal)),
							Progress: ProcessProgress{CommittedSteps: 1}, Waits: waits,
						}}})
					}
					if err := store.Append(t.Context(), must(NewBatch(root, 0, 0, records...))); err != nil {
						t.Fatal(err)
					}
					ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
					defer cancel()
					handle := must(runtime.Recover(ctx, program, root))
					result := must(handle.Await(ctx))
					if output := must(result.Output()); output != 42 {
						t.Fatalf("restored signal output=%d", output)
					}
				})
			}
		})
	}
}

func TestRecoveryAdmitsEachTerminalVariant(t *testing.T) {
	for _, test := range []struct {
		name        string
		termination Termination
	}{
		{"completed", Termination{output: must(EncodePayload("input"))}},
		{"failed", Termination{failure: NewFailureClassification(FailureKindExternal, "test.external_failure").Failure("external failure")}},
		{"canceled", Termination{cause: TerminationCauseHostCancellation, reason: "host canceled"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			log := integrityInitialLog(t)
			started := log.Entries[0].Record.(Started)
			checkpoint := Checkpoint{StartedProcesses: 1, Processes: []ProcessCheckpoint{{
				Started: started, Terminal: test.termination, ExitedAt: started.At,
			}}}
			records := []Record{started, newActivation()}
			switch test.termination.Status() {
			case StatusCompleted:
				records = append(records, Stepped{Process: log.Root, Step: 1, Transition: must(Complete(started.Input)), At: recordedNow()})
				checkpoint.Processes[0].Progress.CommittedSteps = 1
			case StatusFailed:
				records = append(records, ExecutionFailed{Process: log.Root, Failure: test.termination.failure, At: started.At})
			case StatusCanceled:
				records = append(records, ControlRequested{Process: log.Root, Kind: ControlKindCancel, Reason: test.termination.Reason(), At: started.At})
			}
			records = append(records, Exited{Process: log.Root, Termination: test.termination, At: started.At}, checkpoint)
			store := NewMemoryStore()
			if err := store.Append(t.Context(), must(NewBatch(log.Root, 0, 0, records...))); err != nil {
				t.Fatal(err)
			}
			runtime, program := integrityRuntime(t, store)
			handle := must(runtime.Recover(t.Context(), program, log.Root))
			result := must(handle.Await(t.Context()))
			if actual := result.Termination(); !actual.equal(test.termination) {
				t.Fatalf("restored termination=%+v, want %+v", actual, test.termination)
			}
		})
	}
}
