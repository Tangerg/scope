package run

import (
	"context"
	jsonv2 "encoding/json/v2"
	"testing"

	"github.com/Tangerg/scope/jsonschema"
)

func TestSignalAdmissionReachesStep(t *testing.T) {
	for _, source := range []string{"live", "replay", "checkpoint"} {
		t.Run(source, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
			defer cancel()
			runtime := kernelRuntime(t, Config{})
			d := kernelDescriptor(t, "test.signal_admission")
			seen := make(chan bool, 2)
			definition := &boundaryDefinition{descriptor: d, step: func(_ context.Context, turn Turn) (Transition, error) {
				if turn.Step == 1 {
					return Yield(0, nil, kernelWait())
				}
				for _, message := range turn.Messages.All {
					signal := message.(Signal)
					seen <- signal.Payload().checked.Value().Equal(d.SignalSchema())
				}
				return Complete(2, turn.Messages.At(0).(Signal).Payload())
			}}
			program := controlValue(runtime.Build().Bind[int, int](BindingConfig{Definition: definition, Revision: "test"}))
			handle := controlValue(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
			waitForKernelStep(t, ctx, handle, 1)
			if err := handle.Pause(ctx, "collect both signals"); err != nil {
				t.Fatal(err)
			}
			payload := controlValue(EncodePayload(42))
			ordinary := controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("ordinary")), Payload: payload}))
			answer := controlValue(answerSignal(kernelWait().Key, payload))
			if accepted, err := handle.DeliverSignals(ctx, ordinary, answer); err != nil || !accepted {
				t.Fatalf("admitted=%t error=%v", accepted, err)
			}
			if source != "live" {
				log := controlValue(runtime.History(ctx, handle.ID()))
				records := make([]Record, 0, len(log.Entries)+1)
				for _, entry := range log.Entries {
					records = append(records, entry.Record)
				}
				if source == "checkpoint" {
					state := controlValue(restoreTree(ctx, runtime.config.ProgramResolver, program.Erase(), log))
					records = append(records, controlValue(state.checkpoint()))
				}
				store := NewMemoryStore()
				wire := controlValue(jsonv2.Marshal(controlValue(NewBatch(log.Root, 0, 0, records...)).Entries()))
				var restored []Entry
				if err := jsonv2.Unmarshal(wire, &restored); err != nil {
					t.Fatal(err)
				}
				for index := range restored {
					records[index] = restored[index].Record
				}
				if err := store.Append(ctx, controlValue(NewBatch(log.Root, 0, 0, records...))); err != nil {
					t.Fatal(err)
				}
				replacement := kernelRuntime(t, Config{Store: store})
				handle = controlValue(replacement.Recover(ctx, program, log.Root))
			}
			if err := handle.Resume(ctx); err != nil {
				t.Fatal(err)
			}
			if output := controlValue(controlValue(handle.Await(ctx)).Output()); output != 42 {
				t.Fatalf("forwarded output = %d", output)
			}
			if ordinary.Payload().checked.Value().Valid() || answer.Payload().checked.Value().Valid() {
				t.Fatal("delivery changed the caller's signals")
			}
			for _, kind := range []string{"ordinary", "answer"} {
				select {
				case checked := <-seen:
					if !checked {
						t.Errorf("%s signal lost its admission", kind)
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
		})
	}
}

func BenchmarkSignalForwarding(b *testing.B) {
	schema := controlValue(jsonschema.For[[]int]())
	d := controlValue(NewDescriptor(DescriptorConfig{Name: "test.forward", Description: "Forward to an identical output contract.", InputSchema: schema, OutputSchema: schema, SignalSchema: schema}))
	program := controlValue(kernelRuntime(b, Config{}).Build().Bind[[]int, []int](BindingConfig{Definition: &boundaryDefinition{descriptor: d}, Revision: "test"}))
	process := newProcessState(Started{Process: hostStartID().Root(), Program: program.Ref()})
	process.program = program.Erase()
	signal := controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("array")), Payload: controlValue(EncodePayload(make([]int, 1024)))}))
	tree := &treeWriter{state: &treeState{limits: DefaultTreeLimits()}}
	b.ReportAllocs()
	delivery := signalCommand(signalBatch{signal}.unadmitted)
	for b.Loop() {
		records := controlValue(delivery.records(tree, process))
		controlValue(d.AdmitOutput(records[0].(SignalAdmitted).Signal.Payload()))
	}
}
