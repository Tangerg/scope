package run

import (
	"fmt"
	"testing"
	"time"
)

// The parent has exactly enough budget for each grant, completion and exit.
// The second workload delivers external signals before any calls settle.
func BenchmarkMessageReservations(b *testing.B) {
	rt := kernelRuntime(b, Config{})
	program := lifecycleCallProgram(b, rt, replaySameIdentity, DispatcherFunc(unknownDispatch))
	root := hostStartID().Root()
	input := controlValue(EncodePayload(0))
	at := time.Unix(1, 0).UTC()
	for _, count := range []int{1, 16, 512, 2048} {
		limits := DefaultTreeLimits()
		limits.MaxActiveChildren = uint32(count)
		start := Started{Process: root, Program: program.ProgramRef(), Input: input, Limits: limits, At: at}
		measure := func(name string, effects []Effect, records []Record) {
			step := Stepped{Process: root, Step: 1, Transition: controlValue(Yield(0, effects)), At: at}
			batch := controlValue(NewBatch(root, 0, 0, append([]Record{start, Activated{}, step}, records...)...))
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
			key := controlValue(ParseChildKey(fmt.Sprintf("worker-%d", i)))
			effects[i] = controlValue(NewChildStartEffect(ChildSpec{Key: key, ProgramRef: start.Program, Input: input, Budget: Budget{Messages: NewQuota(1)}}))
			records[i] = Spawned{Process: controlValue(root.Child(key)), Program: start.Program, Position: EffectPosition{Step: 1, Index: uint32(i)}, At: at}
		}
		measure("grants", effects, records)
		start.Budget.Messages = NewQuota(2 * uint64(count))
		for i := range count {
			effects[i] = controlValue(NewDispatcherEffect(input, replaySameIdentity))
			signal := controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID(fmt.Sprintf("message-%d", i))), Payload: input}))
			records[i] = SignalAdmitted{Process: root, Signal: signal, At: at}
		}
		measure("signals", effects, records)
	}
}
