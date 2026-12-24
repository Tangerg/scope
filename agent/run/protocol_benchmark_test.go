package run

import (
	"context"
	jsonv2 "encoding/json/v2"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Tangerg/scope/jsonschema"
)

func BenchmarkRepeatedDelivery(b *testing.B) {
	number, text := must(jsonschema.For[int]()), must(jsonschema.For[string]())
	definition := &boundaryDefinition{
		descriptor: must(NewDescriptor(DescriptorConfig{
			Name: "benchmark.signals", Description: "Wait while signals arrive.", InputSchema: number, OutputSchema: number, SignalSchema: text,
		})),
		step: func(context.Context, Turn) (Transition, error) { return Yield(nil, kernelWait()) },
	}
	for _, sample := range []struct{ signals, payload int }{{1, 32}, {1, 64 << 10}, {16, 32}, {128, 32}, {2048, 32}} {
		b.Run(fmt.Sprintf("signals_%d/payload_%d", sample.signals, sample.payload), func(b *testing.B) {
			runtime := kernelRuntime(b, Config{})
			program := must(runtime.Build().Bind[int, int](BindingConfig{Definition: definition, Revision: "one"}))
			handle := must(runtime.Start(b.Context(), program, StartRequest[int]{ID: hostStartID()}))
			if err := handle.Pause(b.Context(), "keep the signals queued"); err != nil {
				b.Fatal(err)
			}
			signals := make([]Signal, sample.signals)
			for index := range signals {
				signals[index] = inputSignal(fmt.Sprintf("signal-%d", index), must(EncodePayload(strings.Repeat("x", sample.payload))))
			}
			if admitted, err := handle.DeliverSignals(b.Context(), signals...); err != nil || !admitted {
				b.Fatalf("first delivery = %t, %v", admitted, err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if admitted, err := handle.DeliverSignals(b.Context(), signals...); err != nil || admitted {
					b.Fatalf("repeated delivery = %t, %v", admitted, err)
				}
			}
		})
	}
}

func BenchmarkStartIntent(b *testing.B) {
	program := treeFixtureProgram(b, kernelRuntime(b, Config{}), 0, true, false, Budget{})
	for _, size := range []int{32, 64 << 10} {
		started := Started{Process: hostStartID().Root(), Program: program.Ref(), Input: must(EncodePayload(strings.Repeat("x", size))), Limits: DefaultTreeLimits(), At: time.Unix(1, 0).UTC()}
		b.Run(fmt.Sprintf("payload_%d", size), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := started.IntentDigest(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkProtocol(b *testing.B) {
	root := must(ParseProcessID("root"))
	data := must(EncodePayload(42))
	signal := must(NewSignal(SignalConfig{ID: must(ParseSignalID("input")), Payload: data}))
	inbox := make([]Message, 0, 96)
	effects := make([]Effect, 0, 96)
	for index := range 32 {
		child := fixtureChild(root, strconv.Itoa(index))
		inbox = append(inbox,
			signal,
			Completion{Effect: EffectID{Process: root, Step: uint64(index + 1)}, Outcome: must(NewSettlement(SettlementStatusSucceeded, data))},
			Exit{Child: child, Termination: Termination{output: data}},
		)
		effects = append(effects,
			must(NewDispatcherEffect(data, replayNever)),
			must(NewChildSignalEffect(child, signal)),
			must(NewChildCancelEffect(child, "finished")),
		)
	}
	wire := must(jsonv2.Marshal(must(NewInbox(inbox...))))
	declared := must(Yield(effects))
	encoded := must(jsonv2.Marshal(declared))
	b.Run("restore_effects", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			var decoded Transition
			if err := jsonv2.Unmarshal(encoded, &decoded); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("restore_inbox", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			var decoded Inbox
			if err := jsonv2.Unmarshal(wire, &decoded); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("yield", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := Yield(effects); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("compare", func(b *testing.B) {
		var after Transition
		if err := jsonv2.Unmarshal(encoded, &after); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		for b.Loop() {
			if !declared.equal(after) {
				b.Fatal("changed transition")
			}
		}
	})
}

func BenchmarkSignalLifecycle(b *testing.B) {
	program := treeFixtureProgram(b, kernelRuntime(b, Config{}), 0, true, false, Budget{})
	root := hostStartID().Root()
	at := time.Unix(1, 0).UTC()
	id := must(ParseSignalID("input"))
	large := strings.Repeat("x", 64<<10)
	for _, sample := range []struct {
		name    string
		payload Payload
	}{
		{"small", must(EncodePayload(42))},
		{"text", must(EncodePayload(large))},
		{"object", must(EncodePayload(struct{ Text string }{large}))},
	} {
		payload := sample.payload
		start := Started{Process: root, Program: program.Ref(), Input: must(EncodePayload(0)), Limits: DefaultTreeLimits(), At: at}
		signal := must(NewSignal(SignalConfig{ID: id, Payload: payload}))
		log := Log{Root: root, Entries: must(NewBatch(root, 0, 0, start, newActivation(), SignalAdmitted{Process: root, Signal: signal, At: at})).Entries()}
		body := must(jsonv2.Marshal(log))
		b.Run("admit/"+sample.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				record := SignalAdmitted{Process: root, Signal: must(NewSignal(SignalConfig{ID: id, Payload: payload})), At: at}
				batch, err := NewBatch(root, 1, 2, record)
				if err != nil {
					b.Fatal(err)
				}
				var received signalReceipts
				signal := batch.entries[0].Record.(SignalAdmitted).Signal
				if err := received.admit(signal.receipt); err != nil {
					b.Fatal(err)
				}
				received.add(signal.receipt, 1)
			}
		})
		b.Run("validate/"+sample.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if err := log.Validate(); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run("restore/"+sample.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				var restored Log
				if err := jsonv2.Unmarshal(body, &restored); err != nil {
					b.Fatal(err)
				}
				if err := restored.Validate(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkAnsweredWaitCheckpoint(b *testing.B) {
	program := treeFixtureProgram(b, kernelRuntime(b, Config{}), 0, true, false, Budget{})
	root := hostStartID().Root()
	at := time.Unix(1, 0).UTC()
	payload := must(EncodePayload(1))
	state := must(NewExecutionState("sum", payload))
	wait := kernelWait()
	wait.Question = must(EncodePayload(strings.Repeat("q", 4096)))
	for _, n := range []int{0, 128} {
		records := []Record{Started{Process: root, Program: program.Ref(), Input: payload, Limits: DefaultTreeLimits(), At: at}, newActivation()}
		var delivered int
		for i := 0; i <= n; i++ {
			wait.Key = must(ParseWaitKey(fmt.Sprintf("wait-%d", i)))
			records = append(records, Stepped{Process: root, Step: uint64(i + 1), Messages: delivered, Transition: must(Yield(nil, wait)), At: at})
			if i < n {
				signal := must(answerSignal(wait.Key, payload))
				records = append(records, SignalAdmitted{Process: root, Signal: signal, At: at})
				delivered = 1
			}
		}
		log := Log{Root: root, Entries: must(NewBatch(root, 0, 0, records...)).Entries()}
		process := must(log.fold(nil)).rootProcess
		b.Run(fmt.Sprintf("consumed_%d", n), func(b *testing.B) {
			b.ReportAllocs()
			var body []byte
			for b.Loop() {
				var err error
				checkpoint := Checkpoint{StartedProcesses: 1, Processes: []ProcessCheckpoint{process.materialize(state)}}
				_, body, err = EncodeRecord(checkpoint)
				if err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(len(body)), "encoded_B")
		})
	}
}
