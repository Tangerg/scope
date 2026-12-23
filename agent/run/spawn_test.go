package run

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestChildUsesTheTermsOfItsOwnIntent(t *testing.T) {
	log := integrityInitialLog(t)
	root := log.Entries[0].Record.(Started)
	first := ChildSpec{Key: must(ParseChildKey("first")), Program: root.Program, Input: root.Input, Timeout: time.Minute, Budget: Budget{Steps: NewQuota(1)}}
	second := first
	second.Key = must(ParseChildKey("second"))
	second.Input = must(EncodePayload("different"))
	second.Timeout = 0
	second.Budget.Steps = NewQuota(3)
	transition := must(Yield([]Effect{must(NewChildStartEffect(first)), must(NewChildStartEffect(second))}))
	prepared := integrityAppend(log, Stepped{Process: log.Root, Step: 1, Transition: transition, At: root.At})
	for index, want := range []ChildSpec{first, second} {
		child := must(log.Root.Child(want.Key))
		spawned := Spawned{Process: child, Program: root.Program, Position: EffectPosition{Step: 1, Index: uint32(index)}, At: root.At}
		full := integrityAppend(prepared, spawned)
		var decoded Log
		if err := jsonv2.Unmarshal(must(jsonv2.Marshal(full)), &decoded); err != nil {
			t.Fatal(err)
		}
		state := must(decoded.fold(nil))
		started := state.lookup(child).started
		got := ChildSpec{Key: want.Key, Program: started.Program, Input: started.Input, Budget: started.Budget, Capabilities: started.Capabilities}
		if !started.Deadline.IsZero() {
			got.Timeout = started.Deadline.Sub(spawned.At)
		}
		if !got.Equal(want) {
			t.Fatalf("intent %d got %+v, want %+v", index, got, want)
		}
		parent := state.rootProcess
		if _, pending := parent.pending[spawned.Position]; pending || len(parent.pending) != 1 || !parent.inbox.empty() {
			t.Fatalf("intent %d: pending=%d inbox=%+v", index, len(parent.pending), parent.inbox)
		}
	}
}

func BenchmarkChildAdmission(b *testing.B) {
	runtime := kernelRuntime(b, Config{})
	program := treeFixtureProgram(b, runtime, 1, false, false, Budget{})
	root := hostStartID().Root()
	at := time.Unix(1, 0).UTC()
	limits := DefaultTreeLimits()
	limits.MaxActiveChildren = 1024
	start := Started{Process: root, Program: program.Ref(), Input: must(EncodePayload(0)), Limits: limits, At: at}
	for _, count := range []int{1, 16, 512} {
		effects := make([]Effect, count)
		var records []Record
		for i := range count {
			key := must(ParseChildKey(fmt.Sprintf("child-%d", i)))
			input := must(EncodePayload(i))
			effects[i] = must(NewChildStartEffect(ChildSpec{Key: key, Program: start.Program, Input: input}))
			child := must(root.Child(key))
			records = append(records, Spawned{Process: child, Program: start.Program, Position: EffectPosition{Step: 1, Index: uint32(i)}, At: at})
		}
		step := Stepped{Process: root, Step: 1, Transition: must(Yield(effects)), At: at}
		batch := must(NewBatch(root, 0, 0, append([]Record{start, newActivation(), step}, records...)...))
		log := Log{Root: root, Entries: batch.Entries()}
		b.Run(fmt.Sprintf("replay-%d", count), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if err := log.Validate(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
	key := must(ParseChildKey("large"))
	child := must(root.Child(key))
	records := []Record{Spawned{Process: child, Program: start.Program, Position: EffectPosition{Step: 1}, At: at}}
	b.Run("append", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			batch, err := NewBatch(root, 1, 3, records...)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportMetric(float64(batch.RecordBytes()), "encoded-B")
		}
	})
}

func TestActiveChildLimitReleasesAtExitBeforeConsumption(t *testing.T) {
	initial := integrityInitialLog(t)
	root := initial.Entries[0].Record.(Started)
	root.Limits.MaxActiveChildren = 1
	initial.Entries[0].Record = root
	var effects []Effect
	var children []Spawned
	for i, name := range []string{"first", "second"} {
		key := must(ParseChildKey(name))
		effects = append(effects, must(NewChildStartEffect(ChildSpec{Key: key, Program: root.Program, Input: root.Input})))
		children = append(children, Spawned{Process: must(root.Process.Child(key)), Program: root.Program, Position: EffectPosition{Step: 1, Index: uint32(i)}, At: root.At})
	}
	log := integrityAppend(initial, Stepped{Process: root.Process, Step: 1, Transition: must(Yield(effects)), At: root.At}, children[0])
	if err := integrityAppend(log, children[1]).Validate(); !errors.Is(err, ErrResourceLimitExceeded) {
		t.Fatalf("two active children: %v", err)
	}
	after := integrityAppend(log, Stepped{Process: children[0].Process, Step: 1, Transition: must(Complete(root.Input)), At: root.At}, Exited{Process: children[0].Process, Termination: Termination{output: root.Input}, At: root.At}, children[1])
	if err := after.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestSpawnGrantFollowsOnlyTheDurableStart(t *testing.T) {
	for _, committed := range []bool{false, true} {
		t.Run(fmt.Sprintf("committed=%t", committed), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
			defer cancel()
			store := NewMemoryStore()
			interrupted := errors.New("spawn append interrupted")
			fault := &lifecycleFaultStore{store: store, kind: RecordKindSpawned, cause: interrupted, commitFirst: committed}
			config := Config{Store: fault, Budget: Budget{Messages: NewQuota(3)}}
			runtime := kernelRuntime(t, config)
			program := treeFixtureProgram(t, runtime, 1, false, false, Budget{Messages: NewQuota(1)})
			h := must(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
			if _, err := h.Await(ctx); !errors.Is(err, interrupted) {
				t.Fatalf("missing store failure: %v", err)
			}
			if p := runtime.writers.lookup(h.ID()).state.rootProcess; p.allocated != (allocation{}) || p.startedChildren() != 0 {
				t.Fatal("writer spent a grant before receiving acknowledgement")
			}
			config.Store = store
			recovered := kernelRuntime(t, config)
			handle := must(recovered.Recover(ctx, program, h.ID()))
			if output := must(must(handle.Await(ctx)).Output()); output != 1 {
				t.Fatalf("child exits = %d", output)
			}
			log := must(recovered.History(ctx, h.ID()))
			replay := must(restoreTree(ctx, recovered.config.ProgramResolver, program.Erase(), log))
			for _, p := range []*processState{recovered.writers.lookup(h.ID()).state.rootProcess, replay.rootProcess} {
				if p.allocated != (allocation{Messages: 1}) || p.startedChildren() != 1 {
					t.Fatalf("unexpected grant %v for %d children", p.allocated, p.startedChildren())
				}
			}
		})
	}
}
