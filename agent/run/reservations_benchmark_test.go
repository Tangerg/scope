package run

import (
	"fmt"
	"testing"
	"time"
)

// The parent has exactly enough budget for each grant, completion and exit.
// The second workload delivers external signals before any calls settle.
func BenchmarkMessageReservations(b *testing.B) {
	runtime := kernelRuntime(b, Config{})
	program := lifecycleCallProgram(b, runtime, replaySameIdentity, DispatcherFunc(unknownDispatch))
	root := hostStartID().Root()
	input := must(EncodePayload(0))
	at := time.Unix(1, 0).UTC()
	for _, count := range []int{1, 16, 512, 2048} {
		limits := DefaultTreeLimits()
		limits.MaxActiveChildren = uint32(count)
		start := Started{Process: root, Program: program.Ref(), Input: input, Limits: limits, At: at}
		measure := func(name string, effects []Effect, records []Record) {
			step := Stepped{Process: root, Step: 1, Transition: must(Yield(0, effects)), At: at}
			batch := must(NewBatch(root, 0, 0, append([]Record{start, Activated{}, step}, records...)...))
			log := Log{Root: root, Entries: batch.Entries()}
			b.Run(fmt.Sprintf("%s-%d", name, count), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if err := log.Validate(); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
		effects := make([]Effect, count)
		records := make([]Record, count)
		start.Budget.Messages = NewQuota(3 * uint64(count))
		for i := range count {
			key := must(ParseChildKey(fmt.Sprintf("worker-%d", i)))
			effects[i] = must(NewChildStartEffect(ChildSpec{Key: key, Program: start.Program, Input: input, Budget: Budget{Messages: NewQuota(1)}}))
			records[i] = Spawned{Process: must(root.Child(key)), Program: start.Program, Position: EffectPosition{Step: 1, Index: uint32(i)}, At: at}
		}
		measure("grants", effects, records)
		start.Budget.Messages = NewQuota(2 * uint64(count))
		for i := range count {
			effects[i] = must(NewDispatcherEffect(input, replaySameIdentity))
			signal := must(NewSignal(SignalConfig{ID: must(ParseSignalID(fmt.Sprintf("message-%d", i))), Payload: input}))
			records[i] = SignalAdmitted{Process: root, Signal: signal, At: at}
		}
		measure("signals", effects, records)
	}
}
