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
		signal := Signal{ID: controlValue(ParseSignalID("input")), Payload: payload}
		var receipts signalReceipts
		if err := receipts.record(signal); err != nil {
			b.Fatal(err)
		}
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
	signal := Signal{ID: controlValue(ParseSignalID("input")), Payload: data}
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
