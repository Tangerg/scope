package run

import (
	"context"
	"fmt"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func BenchmarkCheckpointDelivery(b *testing.B) {
	program := treeFixtureProgram(b, kernelRuntime(b, Config{}), 0, true, false, Budget{})
	root := hostStartID().Root()
	input := controlValue(EncodePayload(1))
	state := controlValue(NewExecutionState("sum", input))
	start := Started{Process: root, Program: program.ProgramRef(), Input: input, Limits: DefaultTreeLimits(), At: time.Unix(1, 0).UTC()}
	for _, sample := range []struct{ total, queued int }{{0, 0}, {1, 1}, {128, 128}, {2048, 1}, {2048, 2048}} {
		p := ProcessCheckpoint{Started: start, State: state, Progress: ProcessProgress{CommittedSteps: 1}}
		var inbox []Message
		for i := range sample.total {
			msg := controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID(fmt.Sprintf("m%06d", i))), Payload: input}))
			if i+sample.queued >= sample.total {
				inbox = append(inbox, msg)
			} else {
				p.PriorReceipts = append(p.PriorReceipts, msg.receipt)
			}
		}
		p.Inbox = controlValue(NewInbox(inbox...))
		log := Log{Root: root, Entries: []Entry{{LSN: LSN(sample.total + 4), Epoch: 1, Record: Checkpoint{Processes: []ProcessCheckpoint{p}}}}}
		if err := log.Validate(); err != nil {
			b.Fatal(err)
		}
		key := fmt.Sprintf("receipts_%d/queued_%d", sample.total, sample.queued)
		restored := controlValue(log.fold(nil))
		b.Run(key+"/encode", func(b *testing.B) {
			var body []byte
			for b.Loop() {
				cp := Checkpoint{Processes: []ProcessCheckpoint{restored.rootProcess.materialize(state)}}
				var err error
				_, body, err = EncodeRecord(cp)
				if err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(len(body)), "encoded_B")
		})
		b.Run(key+"/recover", func(b *testing.B) {
			for b.Loop() {
				if err := log.Validate(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// The host still owns every Unknown. Recovery must preserve these effects
// for resolution without dispatching or scheduling any of them.
func BenchmarkSuspendedEffects(b *testing.B) {
	for _, count := range []int{1, 128, 2048} {
		compiler := kernelRuntime(b, Config{})
		root := hostStartID().Root()
		now := time.Unix(1, 0).UTC()
		effects := make([]Effect, count)
		for i := range effects {
			effects[i] = controlValue(NewDispatcherEffect(nullPayload, replaySameIdentity))
		}
		transition := controlValue(Yield(0, effects))
		definition := &boundaryDefinition{descriptor: kernelDescriptor(b, "test.suspended"), step: func(context.Context, Turn) (Transition, error) { return transition, nil }}
		var calls atomic.Int64
		outcome := controlValue(NewSettlement(SettlementStatusUnknown, nullPayload))
		program := controlValue(Bind[int, int](compiler.Compiler(), BindingConfig{Definition: definition, Revision: "one", Dispatcher: DispatcherFunc(func(context.Context, EffectRequest, DeltaEmitter) (Settlement, error) {
			calls.Add(1)
			return outcome, nil
		})}))
		start := Started{Process: root, Program: program.ProgramRef(), Input: controlValue(EncodePayload(0)), At: now, Limits: DefaultTreeLimits()}
		step := Stepped{Process: root, Step: 1, Transition: transition, At: now}
		records := []Record{start, Activated{}, step}
		for intent := range step.Intents() {
			records = append(records, EffectSettled{ID: intent.ID, Outcome: outcome, At: now})
		}
		prefix := Log{Root: root, Entries: controlValue(NewBatch(root, 0, 0, records...)).Entries()}
		state := controlValue(prefix.fold(nil))
		capture := controlValue(NewExecutionState("test.boundary", 0))
		cut := Checkpoint{Processes: []ProcessCheckpoint{state.rootProcess.materialize(capture)}}
		batch := controlValue(NewBatch(root, 0, 0, append(records, cut)...))
		if err := compiler.Restorable(b.Context(), program, Log{Root: root, Entries: batch.Entries()}); err != nil {
			b.Fatal(err)
		}
		b.Run("inspect/"+strconv.Itoa(count), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				view := state.inspect()
				if len(view.Processes[0].PendingEffects) != count {
					b.Fatal("missing interrupted calls")
				}
			}
		})
		b.Run("snapshot/"+strconv.Itoa(count), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				cp := state.rootProcess.materialize(capture)
				if len(cp.Pending) != count {
					b.Fatal("lost checkpoint effects")
				}
			}
		})
		b.Run("recover/"+strconv.Itoa(count), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				store := NewMemoryStore()
				if err := store.Append(b.Context(), batch); err != nil {
					b.Fatal(err)
				}
				rt := controlValue(New(b.Context(), Config{Build: kernelTestBuild, Store: store}))
				if _, err := rt.Recover(b.Context(), program, root); err != nil {
					b.Fatal(err)
				}
				if err := rt.Close(b.Context()); err != nil {
					b.Fatal(err)
				}
			}
			if calls.Load() != 0 {
				b.Fatal("replayed an Unknown")
			}
		})
	}
}
