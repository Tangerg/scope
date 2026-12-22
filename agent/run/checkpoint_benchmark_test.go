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
	input := must(EncodePayload(1))
	state := must(NewExecutionState("sum", input))
	start := Started{Process: root, Program: program.Ref(), Input: input, Limits: DefaultTreeLimits(), At: time.Unix(1, 0).UTC()}
	for _, sample := range []struct{ total, queued int }{{0, 0}, {1, 1}, {128, 128}, {2048, 1}, {2048, 2048}} {
		p := ProcessCheckpoint{Started: start, State: state, Progress: ProcessProgress{CommittedSteps: 1}}
		var inbox []Message
		for i := range sample.total {
			signal := must(NewSignal(SignalConfig{ID: must(ParseSignalID(fmt.Sprintf("m%06d", i))), Payload: input}))
			if i+sample.queued >= sample.total {
				inbox = append(inbox, signal)
			} else {
				p.PriorReceipts = append(p.PriorReceipts, signal.receipt)
			}
		}
		p.Inbox = must(NewInbox(inbox...))
		log := Log{Root: root, Entries: []Entry{{LSN: LSN(sample.total + 4), Epoch: 1, Record: Checkpoint{Processes: []ProcessCheckpoint{p}}}}}
		if err := log.Validate(); err != nil {
			b.Fatal(err)
		}
		key := fmt.Sprintf("receipts_%d/queued_%d", sample.total, sample.queued)
		restored := must(log.fold(nil))
		b.Run(key+"/encode", func(b *testing.B) {
			var body []byte
			for b.Loop() {
				checkpoint := Checkpoint{Processes: []ProcessCheckpoint{restored.rootProcess.materialize(state)}}
				var err error
				_, body, err = EncodeRecord(checkpoint)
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
		build := kernelRuntime(b, Config{})
		root := hostStartID().Root()
		now := time.Unix(1, 0).UTC()
		effects := make([]Effect, count)
		for i := range effects {
			effects[i] = must(NewDispatcherEffect(nullPayload, replaySameIdentity))
		}
		transition := must(Yield(0, effects))
		definition := &boundaryDefinition{descriptor: kernelDescriptor(b, "test.suspended"), step: func(context.Context, Turn) (Transition, error) { return transition, nil }}
		var calls atomic.Int64
		outcome := must(NewSettlement(SettlementStatusUnknown, nullPayload))
		program := must(build.Build().Bind[int, int](BindingConfig{Definition: definition, Revision: "one", Dispatcher: DispatcherFunc(func(context.Context, EffectRequest, DeltaEmitter) (Settlement, error) {
			calls.Add(1)
			return outcome, nil
		})}))
		start := Started{Process: root, Program: program.Ref(), Input: must(EncodePayload(0)), At: now, Limits: DefaultTreeLimits()}
		step := Stepped{Process: root, Step: 1, Transition: transition, At: now}
		records := []Record{start, Activated{}, step}
		for intent := range step.Intents() {
			records = append(records, EffectSettled{ID: intent.ID, Outcome: outcome, At: now})
		}
		prefix := Log{Root: root, Entries: must(NewBatch(root, 0, 0, records...)).Entries()}
		state := must(prefix.fold(nil))
		capture := must(NewExecutionState("test.boundary", 0))
		cut := Checkpoint{Processes: []ProcessCheckpoint{state.rootProcess.materialize(capture)}}
		batch := must(NewBatch(root, 0, 0, append(records, cut)...))
		if err := build.VerifyRecovery(b.Context(), program, Log{Root: root, Entries: batch.Entries()}); err != nil {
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
				process := state.rootProcess.materialize(capture)
				if len(process.Pending) != count {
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
				runtime := must(New(b.Context(), Config{Build: kernelTestBuild, Store: store}))
				if _, err := runtime.Recover(b.Context(), program, root); err != nil {
					b.Fatal(err)
				}
				if err := runtime.Close(b.Context()); err != nil {
					b.Fatal(err)
				}
			}
			if calls.Load() != 0 {
				b.Fatal("replayed an Unknown")
			}
		})
	}
}
