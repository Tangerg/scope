package run

import (
	jsonv2 "encoding/json/v2"
	"fmt"
	"strings"
	"testing"
	"time"
)

func BenchmarkReceiptAndIntent(b *testing.B) {
	program := treeFixtureProgram(b, kernelRuntime(b, Config{}), 0, true, false, Budget{})
	for _, size := range []int{32, 64 << 10} {
		payload := controlValue(EncodePayload(strings.Repeat("x", size)))
		signal := controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("input")), Payload: payload}))
		var receipts signalReceipts
		receipts.index(signal.receipt, 1)
		batch := signalBatch{signal}
		b.Run(fmt.Sprintf("retry/%d", size), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if fresh, err := batch.unadmitted(receipts); err != nil || len(fresh) != 0 {
					b.Fatalf("retry returned %d new signals, error %v", len(fresh), err)
				}
			}
		})
		started := Started{Process: hostStartID().Root(), Program: program.ProgramRef(), Input: payload, Limits: DefaultTreeLimits(), At: time.Unix(1, 0).UTC()}
		b.Run(fmt.Sprintf("start/%d", size), func(b *testing.B) {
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
	root := controlValue(ParseProcessID("root"))
	child := controlValue(root.Child(controlValue(ParseChildKey("worker"))))
	data := controlValue(EncodePayload(42))
	signal := controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("input")), Payload: data}))
	inbox := make([]Message, 0, 96)
	effects := make([]Effect, 0, 96)
	for index := range 32 {
		inbox = append(inbox,
			signal,
			Completion{Effect: EffectID{Process: root, Step: uint64(index + 1)}, Outcome: controlValue(NewSettlement(SettlementStatusSucceeded, data))},
			Exit{Child: child, Termination: Termination{output: data}},
		)
		effects = append(effects,
			controlValue(NewDispatcherEffect(data, replayNever)),
			controlValue(NewChildSignalEffect(child, signal)),
			controlValue(NewChildCancelEffect(child, "finished")),
		)
	}
	wire := controlValue(jsonv2.Marshal(controlValue(NewInbox(inbox...))))
	declared := controlValue(Yield(0, effects))
	encoded := controlValue(jsonv2.Marshal(declared))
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
			if _, err := Yield(0, effects); err != nil {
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

// Measure construction with the initial admission as well as retrying
// the same Signal. Replay of a stored record includes wire decoding.
func BenchmarkSignalLifecycle(b *testing.B) {
	program := treeFixtureProgram(b, kernelRuntime(b, Config{}), 0, true, false, Budget{})
	root := hostStartID().Root()
	at := time.Unix(1, 0).UTC()
	id := controlValue(ParseSignalID("input"))
	large := strings.Repeat("x", 64<<10)
	for _, sample := range []struct {
		name    string
		payload Payload
	}{
		{"small", controlValue(EncodePayload(42))},
		{"text", controlValue(EncodePayload(large))},
		{"object", controlValue(EncodePayload(struct{ Text string }{large}))},
	} {
		payload := sample.payload
		start := Started{Process: root, Program: program.ProgramRef(), Input: controlValue(EncodePayload(0)), Limits: DefaultTreeLimits(), At: at}
		signal := controlValue(NewSignal(SignalConfig{ID: id, Payload: payload}))
		log := Log{Root: root, Entries: controlValue(NewBatch(root, 0, 0, start, Activated{}, SignalAdmitted{Process: root, Signal: signal, At: at})).Entries()}
		body := controlValue(jsonv2.Marshal(log))
		b.Run("admit/"+sample.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				record := SignalAdmitted{Process: root, Signal: controlValue(NewSignal(SignalConfig{ID: id, Payload: payload})), At: at}
				batch, err := NewBatch(root, 1, 2, record)
				if err != nil {
					b.Fatal(err)
				}
				var received signalReceipts
				signal := batch.entries[0].Record.(SignalAdmitted).Signal
				if err := received.admit(signal); err != nil {
					b.Fatal(err)
				}
				received.index(signal.receipt, 1)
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

// Model one live question after a sequence of consumed answers. The log
// retains the original contracts; a recovery cut only needs the live one.
func BenchmarkAnsweredWaitCheckpoint(b *testing.B) {
	program := treeFixtureProgram(b, kernelRuntime(b, Config{}), 0, true, false, Budget{})
	root := hostStartID().Root()
	at := time.Unix(1, 0).UTC()
	payload := controlValue(EncodePayload(1))
	state := controlValue(NewExecutionState("sum", payload))
	wait := kernelWait()
	wait.Question = controlValue(EncodePayload(strings.Repeat("q", 4096)))
	for _, n := range []int{0, 128} {
		records := []Record{Started{Process: root, Program: program.ProgramRef(), Input: payload, Limits: DefaultTreeLimits(), At: at}, Activated{}}
		var delivered uint32
		for i := 0; i <= n; i++ {
			wait.Key = controlValue(ParseWaitKey(fmt.Sprintf("wait-%d", i)))
			records = append(records, Stepped{Process: root, Step: uint64(i + 1), Delivered: delivered, Transition: controlValue(Yield(delivered, nil, wait)), At: at})
			if i < n {
				signal := controlValue(answerSignal(wait.Key, payload))
				records = append(records, SignalAdmitted{Process: root, Signal: signal, At: at})
				delivered = 1
			}
		}
		log := Log{Root: root, Entries: controlValue(NewBatch(root, 0, 0, records...)).Entries()}
		process := controlValue(log.fold(nil)).rootProcess
		b.Run(fmt.Sprintf("consumed_%d", n), func(b *testing.B) {
			b.ReportAllocs()
			var body []byte
			for b.Loop() {
				var err error
				cp := Checkpoint{Processes: []ProcessCheckpoint{process.materialize(state)}}
				_, body, err = EncodeRecord(cp)
				if err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(len(body)), "encoded_B")
		})
	}
}
