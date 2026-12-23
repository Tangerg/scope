package run

import (
	"context"
	"slices"
	"testing"

	"github.com/Tangerg/scope/jsonschema"
)

func TestSignalAdmissionReachesStep(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	runtime := kernelRuntime(t, Config{})
	d := kernelDescriptor(t, "test.signal_admission")
	var checked []bool
	definition := &boundaryDefinition{descriptor: d, step: func(_ context.Context, turn Turn) (Transition, error) {
		if turn.Step == 1 {
			return Yield(nil, kernelWait())
		}
		answer := turn.Inbox.Messages()[0].(Signal)
		for _, signal := range append(slices.Collect(turn.Inbox.Signals()), answer) {
			checked = append(checked, signal.Payload().checked.Value().Equal(d.SignalSchema()))
		}
		return Complete(answer.Payload())
	}}
	program := must(runtime.Build().Bind[int, int](BindingConfig{Definition: definition, Revision: "test"}))
	handle := must(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
	waitForKernelStep(t, ctx, handle, 1)
	if err := handle.Pause(ctx, "collect both signals"); err != nil {
		t.Fatal(err)
	}
	payload := must(EncodePayload(42))
	ordinary := must(NewSignal(SignalConfig{ID: must(ParseSignalID("ordinary")), Payload: payload}))
	answer := must(answerSignal(kernelWait().Key, payload))
	if accepted, err := handle.DeliverSignals(ctx, ordinary, answer); err != nil || !accepted {
		t.Fatalf("admitted=%t error=%v", accepted, err)
	}
	if err := handle.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	if output := must(must(handle.Await(ctx)).Output()); output != 42 {
		t.Fatalf("forwarded output = %d", output)
	}
	if ordinary.Payload().checked.Value().Valid() || answer.Payload().checked.Value().Valid() {
		t.Fatal("delivery changed the caller's signals")
	}
	if !slices.Equal(checked, []bool{true, true}) {
		t.Fatalf("the ordinary signal and the answer reached the Step checked = %t", checked)
	}
}

func BenchmarkSignalForwarding(b *testing.B) {
	schema := must(jsonschema.For[[]int]())
	d := must(NewDescriptor(DescriptorConfig{Name: "test.forward", Description: "Forward to an identical output contract.", InputSchema: schema, OutputSchema: schema, SignalSchema: schema}))
	program := must(kernelRuntime(b, Config{}).Build().Bind[[]int, []int](BindingConfig{Definition: &boundaryDefinition{descriptor: d}, Revision: "test"}))
	process := newProcessState(Started{Process: hostStartID().Root(), Program: program.Ref()})
	process.program = program.Erase()
	signal := must(NewSignal(SignalConfig{ID: must(ParseSignalID("array")), Payload: must(EncodePayload(make([]int, 1024)))}))
	writer := &treeWriter{state: &treeState{limits: DefaultTreeLimits()}}
	b.ReportAllocs()
	delivery := signalCommand(signalBatch{signal}.unadmitted)
	for b.Loop() {
		records := must(delivery.records(writer, process))
		must(d.AdmitOutput(records[0].(SignalAdmitted).Signal.Payload()))
	}
}
