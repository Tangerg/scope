package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Tangerg/scope/jsonschema"
)

// Each width uses one fully recovered, paused tree and the same number of
// distinct admissions. Recovery and its garbage collection are outside the
// measurement, so it measures the steady commit path rather than startup.
func BenchmarkTreeSignalCommit(b *testing.B) {
	for _, sample := range []struct {
		name      string
		processes int
	}{{"default_root", 1}, {"default_width", 17}, {"expanded_63", 63}} {
		b.Run(sample.name+"/batch_1/ack_0s", func(b *testing.B) {
			program, log := signalCommitFixture(b, sample.processes, uint64(b.N)+uint64(sample.processes))
			records := make([]Record, len(log.Entries))
			for index, entry := range log.Entries {
				records[index] = entry.Record
			}
			store := NewMemoryStore()
			if err := store.Append(b.Context(), controlValue(NewBatch(log.Root, 0, 0, records...))); err != nil {
				b.Fatal(err)
			}
			runtime := controlValue(New(b.Context(), Config{Build: kernelTestBuild, Store: store}))
			handle := controlValue(runtime.Recover(b.Context(), program, log.Root))
			if err := handle.Pause(b.Context(), "synchronize recovered actor"); !errors.Is(err, ErrInvalidProcessControl) {
				b.Fatal(err)
			}
			signals := make([]Signal, b.N)
			for index := range signals {
				signals[index] = controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID(fmt.Sprintf("benchmark-%d", index))), Payload: controlValue(EncodePayload(1))}))
			}
			latencies := make([]time.Duration, b.N)
			b.ReportAllocs()
			b.ResetTimer()
			for index := range b.N {
				started := time.Now()
				accepted, err := handle.DeliverSignals(b.Context(), signals[index])
				latencies[index] = time.Since(started)
				if err != nil || !accepted {
					b.Fatalf("signal admission=%t error=%v", accepted, err)
				}
			}
			b.StopTimer()
			if err := runtime.Close(b.Context()); err != nil {
				b.Fatal(err)
			}
			b.ReportMetric(float64(sample.processes), "processes")
			b.ReportMetric(float64(durationMedian(latencies).Nanoseconds()), "commit_p50_ns")
		})
	}
}

func signalCommitFixture(b *testing.B, processes int, pendingMessages uint64) (Program[int, int], Log) {
	b.Helper()
	store := NewMemoryStore()
	const expandedChildCapacity = 63
	runtime := controlValue(New(b.Context(), Config{Build: kernelTestBuild, Store: store, TreeLimits: TreeLimits{MaxActiveChildren: expandedChildCapacity, MaxPendingMessages: max(defaultMaxPendingMessages, pendingMessages)}}))
	program := treeFixtureProgram(b, runtime, processes-1, true, true, Budget{})
	handle := controlValue(runtime.Start(b.Context(), program, StartRequest[int]{ID: hostStartID()}))
	waiting := 0
	ctx, cancel := context.WithTimeout(b.Context(), kernelTestTimeout)
	defer cancel()
	for entry, err := range runtime.Observe(ctx, handle.ID(), 0) {
		if err != nil {
			b.Fatal(err)
		}
		if stepped, ok := entry.Record.(Stepped); ok && len(stepped.Transition.Waits()) > 0 {
			waiting++
		}
		if waiting == max(1, processes-1) {
			break
		}
	}
	if err := handle.Pause(ctx, "hold the benchmark fixture"); err != nil {
		b.Fatal(err)
	}
	if err := runtime.Close(ctx); err != nil {
		b.Fatal(err)
	}
	log, found, err := store.Load(ctx, handle.ID())
	if err != nil || !found {
		b.Fatalf("fixture load found=%t error=%v", found, err)
	}
	view := controlValue(log.Inspect())
	if len(view.Processes) != processes {
		b.Fatalf("fixture processes=%d want=%d", len(view.Processes), processes)
	}
	return program, log
}

// A step can consume just one message. Replaying a backlog must not copy
// the entire undelivered suffix on every step.
func BenchmarkReplayOneMessageAtATime(b *testing.B) {
	runtime := kernelRuntime(b, Config{})
	definition := &boundaryDefinition{
		descriptor: kernelDescriptor(b, "test.delivery"),
		step:       func(context.Context, Turn) (Transition, error) { return Continue(1) },
	}
	program := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: definition, Revision: "one"}))
	root := hostStartID().Root()
	input := controlValue(EncodePayload(1))
	now := time.Unix(1, 0).UTC()
	start := Started{Process: root, Program: program.ProgramRef(), Input: input, Limits: DefaultTreeLimits(), At: now}
	initial := Log{Root: root, Entries: controlValue(NewBatch(root, 0, 0, start, Activated{})).Entries()}
	for _, count := range []int{1, 64, 4096} {
		records := make([]Record, 0, 2*count)
		for index := range count {
			signal := controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID(strconv.Itoa(index))), Payload: input}))
			records = append(records, SignalAdmitted{Process: root, Signal: signal, At: now})
		}
		for index := range count {
			records = append(records, Stepped{Process: root, Step: uint64(index + 1), Delivered: uint32(count - index), Transition: controlValue(Continue(1)), At: now})
		}
		log := integrityAppend(initial, records...)
		b.Run(strconv.Itoa(count), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := runtime.restore(b.Context(), program.Erase(), log); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

const benchmarkEffectCount = 10_000
const benchmarkEarlyEffect = 100
const benchmarkSampleWindow = 40

// Step-to-dispatch samples include runtime admission, serialization, durable
// append and publication, not merely the Store's inner write. Nearby samples
// suppress scheduling noise while preserving the actual history sizes.
func BenchmarkLongRunEffectCommit(b *testing.B) {
	var early, late, exactEarly, exactLate []time.Duration
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		marks := make(chan time.Time, 1)
		runtime := controlValue(New(b.Context(), Config{Build: kernelTestBuild, Store: NewMemoryStore()}))
		definition := &effectCommitDefinition{descriptor: kernelDescriptor(b, "benchmark.effect_commit"), marks: marks}
		dispatcher := DispatcherFunc(func(_ context.Context, request EffectRequest, _ DeltaEmitter) (Settlement, error) {
			elapsed := time.Since(<-marks)
			step := request.ID().Step
			if step == benchmarkEarlyEffect {
				exactEarly = append(exactEarly, elapsed)
			}
			if step == benchmarkEffectCount {
				exactLate = append(exactLate, elapsed)
			}
			if step >= benchmarkEarlyEffect-benchmarkSampleWindow && step <= benchmarkEarlyEffect {
				early = append(early, elapsed)
			}
			if step >= benchmarkEffectCount-benchmarkSampleWindow {
				late = append(late, elapsed)
			}
			return NewSettlement(SettlementStatusSucceeded, controlValue(ParsePayload(json.RawMessage(`0`))))
		})
		program := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: definition, Dispatcher: dispatcher, Revision: "benchmark"}))
		b.StartTimer()
		if result, err := runtime.Run(b.Context(), program, 0); err != nil || result != benchmarkEffectCount {
			b.Fatalf("long run output=%d error=%v", result, err)
		}
		b.StopTimer()
		if err := runtime.Close(b.Context()); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
	}
	earlyMedian, lateMedian := durationMedian(early), durationMedian(late)
	b.ReportMetric(float64(earlyMedian.Nanoseconds()), "commit100_p50_ns")
	b.ReportMetric(float64(lateMedian.Nanoseconds()), "commit10000_p50_ns")
	b.ReportMetric(float64(lateMedian)/float64(earlyMedian), "history_ratio")
	b.ReportMetric(benchmarkEffectCount, "effects/run")
	b.ReportMetric(float64(durationMedian(exactEarly).Nanoseconds()), "commit100_exact_p50_ns")
	b.ReportMetric(float64(durationMedian(exactLate).Nanoseconds()), "commit10000_exact_p50_ns")
	b.ReportMetric(float64(durationMedian(exactLate))/float64(durationMedian(exactEarly)), "exact_history_ratio")
}

type effectCommitDefinition struct {
	descriptor Descriptor
	marks      chan<- time.Time
}

func (e *effectCommitDefinition) Descriptor() Descriptor { return e.descriptor }

func (e *effectCommitDefinition) Start(Payload) (Execution, error) {
	return &effectCommitExecution{marks: e.marks}, nil
}

func (e *effectCommitDefinition) Restore(_ context.Context, point RestorePoint) (Execution, error) {
	completed, err := point.State.Decode[int]("benchmark.effects")
	if err != nil {
		return nil, err
	}
	return &effectCommitExecution{completed: completed, marks: e.marks}, nil
}

type effectCommitExecution struct {
	completed int
	marks     chan<- time.Time
}

func (e *effectCommitExecution) Snapshot() (ExecutionState, error) {
	return NewExecutionState("benchmark.effects", e.completed)
}

func (e *effectCommitExecution) Step(_ context.Context, turn Turn) (Transition, error) {
	for _, message := range turn.Messages.All {
		if _, ok := message.(Completion); !ok {
			return Transition{}, fmt.Errorf("unexpected benchmark message %T", message)
		}
		e.completed++
	}
	consumed := uint32(turn.Messages.Len())
	if e.completed == benchmarkEffectCount {
		return Complete(consumed, controlValue(EncodePayload(e.completed)))
	}
	e.marks <- time.Now()
	return Yield(consumed, []Effect{controlValue(NewDispatcherEffect(controlValue(ParsePayload(json.RawMessage(`0`))), replayNever))})
}

func durationMedian(samples []time.Duration) time.Duration {
	ordered := slices.Clone(samples)
	slices.Sort(ordered)
	return ordered[len(ordered)/2]
}

// Siblings share one writer. A record is encoded once and by the process that
// proposes it, so neither a larger payload nor a record bound may turn the
// writer into the queue every sibling waits in.
func BenchmarkSiblingEffectCommit(b *testing.B) {
	const siblings, effects = 16, 20
	for _, bytes := range []int{64, 16 << 10} {
		for _, bounded := range []bool{false, true} {
			b.Run(fmt.Sprintf("payload_%d/bounded_%t", bytes, bounded), func(b *testing.B) {
				payload := controlValue(EncodePayload(strings.Repeat("x", bytes)))
				limits := TreeLimits{MaxActiveChildren: siblings}
				if bounded {
					limits.MaxRecordBytes = NewQuota(1 << 20)
				}
				b.ReportAllocs()
				for b.Loop() {
					runtime := controlValue(New(b.Context(), Config{Build: kernelTestBuild, Store: NewMemoryStore(), TreeLimits: limits}))
					child := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{
						Definition: &boundaryDefinition{descriptor: kernelDescriptor(b, "benchmark.sibling"), step: func(_ context.Context, turn Turn) (Transition, error) {
							consumed := uint32(turn.Messages.Len())
							if turn.Step > effects {
								return Complete(consumed, controlValue(EncodePayload(0)))
							}
							return Yield(consumed, []Effect{controlValue(NewDispatcherEffect(payload, replayNever))})
						}},
						Dispatcher: DispatcherFunc(func(context.Context, EffectRequest, DeltaEmitter) (Settlement, error) {
							return NewSettlement(SettlementStatusSucceeded, payload)
						}),
						Revision: "one",
					}))
					program := treeFixtureParent(b, runtime, false, Budget{}, slices.Repeat([]Program[Payload, Payload]{child.Erase()}, siblings)...)
					if _, err := runtime.Run(b.Context(), program, 0); err != nil {
						b.Fatal(err)
					}
					if err := runtime.Close(b.Context()); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

// Recovery reads the newest checkpoint and its suffix, so a tree ten times older
// must not cost ten times more to load and fold.
func BenchmarkRecoveryCutIsBoundedByTheCheckpointInterval(b *testing.B) {
	for _, effects := range []int{benchmarkEarlyEffect * 10, benchmarkEffectCount} {
		b.Run(strconv.Itoa(effects), func(b *testing.B) {
			store := NewMemoryStore()
			runtime := controlValue(New(b.Context(), Config{Build: kernelTestBuild, Store: store}))
			marks := make(chan time.Time, 1)
			definition := &boundedEffectDefinition{effectCommitDefinition: effectCommitDefinition{descriptor: kernelDescriptor(b, "benchmark.recovery_cut"), marks: marks}, effects: effects}
			dispatcher := DispatcherFunc(func(context.Context, EffectRequest, DeltaEmitter) (Settlement, error) {
				<-marks
				return NewSettlement(SettlementStatusSucceeded, controlValue(ParsePayload(json.RawMessage(`0`))))
			})
			program := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: definition, Dispatcher: dispatcher, Revision: "benchmark"}))
			handle := controlValue(runtime.Start(b.Context(), program, StartRequest[int]{ID: hostStartID()}))
			if _, err := handle.Await(b.Context()); err != nil {
				b.Fatal(err)
			}
			if err := runtime.Close(b.Context()); err != nil {
				b.Fatal(err)
			}
			var cut Log
			for b.Loop() {
				var found bool
				var err error
				cut, found, err = store.Load(b.Context(), handle.ID())
				if err != nil || !found {
					b.Fatal(found, err)
				}
				if _, err := cut.fold(nil); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(len(cut.Entries)), "cut_entries")
			b.ReportMetric(float64(cut.Head()), "history_entries")
		})
	}
}

type boundedEffectDefinition struct {
	effectCommitDefinition
	effects int
}

func (b *boundedEffectDefinition) Start(Payload) (Execution, error) {
	return &boundedEffectExecution{marks: b.marks, effects: b.effects}, nil
}

func (b *boundedEffectDefinition) Restore(_ context.Context, point RestorePoint) (Execution, error) {
	completed, err := point.State.Decode[int]("benchmark.effects")
	if err != nil {
		return nil, err
	}
	return &boundedEffectExecution{completed: completed, marks: b.marks, effects: b.effects}, nil
}

type boundedEffectExecution struct {
	completed, effects int
	marks              chan<- time.Time
}

func (b *boundedEffectExecution) Snapshot() (ExecutionState, error) {
	return NewExecutionState("benchmark.effects", b.completed)
}

func (b *boundedEffectExecution) Step(_ context.Context, turn Turn) (Transition, error) {
	b.completed += turn.Messages.Len()
	consumed := uint32(turn.Messages.Len())
	if b.completed == b.effects {
		return Complete(consumed, controlValue(EncodePayload(b.completed)))
	}
	b.marks <- time.Now()
	return Yield(consumed, []Effect{controlValue(NewDispatcherEffect(controlValue(ParsePayload(json.RawMessage(`0`))), replayNever))})
}

// Each run crosses the public binding, Step and durable delivery boundaries.
// The already encoded result isolates admission from user serialization.
func BenchmarkOutputAdmission(b *testing.B) {
	input := controlValue(jsonschema.For[int]())
	output := controlValue(jsonschema.For[[]int]())
	descriptor := controlValue(NewDescriptor(DescriptorConfig{Name: "benchmark.output", Description: "Measure output admission.", InputSchema: input, OutputSchema: output}))
	for _, size := range []int{1, 1024} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			payload := controlValue(EncodePayload(make([]int, size)))
			definition := &boundaryDefinition{descriptor: descriptor, step: func(context.Context, Turn) (Transition, error) { return Complete(0, payload) }}
			compiler := kernelRuntime(b, Config{}).Compiler()
			program := controlValue(Bind[int, []int](compiler, BindingConfig{Definition: definition, Revision: "one"}))
			b.ReportAllocs()
			for b.Loop() {
				runtime := controlValue(New(b.Context(), Config{Store: NewMemoryStore(), Build: kernelTestBuild}))
				output, err := runtime.Run(b.Context(), program, 0)
				if err != nil || len(output) != size {
					b.Fatal(err)
				}
				if err := runtime.Close(b.Context()); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
