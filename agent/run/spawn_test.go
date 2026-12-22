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
	first := ChildSpec{Key: controlValue(ParseChildKey("first")), Program: root.Program, Input: root.Input, Budget: Budget{Steps: NewQuota(1)}}
	second := first
	second.Key = controlValue(ParseChildKey("second"))
	second.Input = controlValue(EncodePayload("different"))
	second.Budget.Steps = NewQuota(3)
	transition := controlValue(Yield(0, []Effect{controlValue(NewChildStartEffect(first)), controlValue(NewChildStartEffect(second))}))
	prepared := integrityAppend(log, Stepped{Process: log.Root, Step: 1, Transition: transition, At: root.At})
	for index, want := range []ChildSpec{first, second} {
		child := controlValue(log.Root.Child(want.Key))
		spawned := Spawned{Process: child, Program: root.Program, Position: EffectPosition{Step: 1, Index: uint32(index)}, At: root.At}
		full := integrityAppend(prepared, spawned)
		var decoded Log
		if err := jsonv2.Unmarshal(controlValue(jsonv2.Marshal(full)), &decoded); err != nil {
			t.Fatal(err)
		}
		state := controlValue(decoded.fold(nil))
		started := state.lookup(child).started
		got := ChildSpec{Key: want.Key, Program: started.Program, Input: started.Input, Budget: started.Budget, Capabilities: started.Capabilities}
		if !got.Equal(want) {
			t.Fatalf("intent %d got %+v, want %+v", index, got, want)
		}
		parent := state.rootProcess
		if _, pending := parent.pending[spawned.Position]; pending || len(parent.pending) != 1 || parent.inbox().Len() != 0 {
			t.Fatalf("intent %d: pending=%d messages=%d", index, len(parent.pending), parent.inbox().Len())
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
	start := Started{Process: root, Program: program.Ref(), Input: controlValue(EncodePayload(0)), Limits: limits, At: at}
	for _, count := range []int{1, 16, 512} {
		effects := make([]Effect, count)
		var records []Record
		for i := range count {
			key := controlValue(ParseChildKey(fmt.Sprintf("child-%d", i)))
			input := controlValue(EncodePayload(i))
			effects[i] = controlValue(NewChildStartEffect(ChildSpec{Key: key, Program: start.Program, Input: input}))
			child := controlValue(root.Child(key))
			records = append(records, Spawned{Process: child, Program: start.Program, Position: EffectPosition{Step: 1, Index: uint32(i)}, At: at})
		}
		step := Stepped{Process: root, Step: 1, Transition: controlValue(Yield(0, effects)), At: at}
		batch := controlValue(NewBatch(root, 0, 0, append([]Record{start, Activated{}, step}, records...)...))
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
	key := controlValue(ParseChildKey("large"))
	child := controlValue(root.Child(key))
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
		key := controlValue(ParseChildKey(name))
		effects = append(effects, controlValue(NewChildStartEffect(ChildSpec{Key: key, Program: root.Program, Input: root.Input})))
		children = append(children, Spawned{Process: controlValue(root.Process.Child(key)), Program: root.Program, Position: EffectPosition{Step: 1, Index: uint32(i)}, At: root.At})
	}
	log := integrityAppend(initial, Stepped{Process: root.Process, Step: 1, Transition: controlValue(Yield(0, effects)), At: root.At}, children[0])
	if err := integrityAppend(log, children[1]).Validate(); !errors.Is(err, ErrResourceLimitExceeded) {
		t.Fatalf("two active children: %v", err)
	}
	after := integrityAppend(log, Stepped{Process: children[0].Process, Step: 1, Transition: controlValue(Complete(0, root.Input)), At: root.At}, Exited{Process: children[0].Process, Termination: Termination{output: root.Input}, At: root.At}, children[1])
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
			cfg := Config{Store: fault, Budget: Budget{Messages: NewQuota(3)}}
			rt := kernelRuntime(t, cfg)
			// One completion, one exit, and exactly one message granted to the child.
			program := treeFixtureProgram(t, rt, 1, false, false, Budget{Messages: NewQuota(1)})
			h := controlValue(rt.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
			if _, err := h.Await(ctx); !errors.Is(err, interrupted) {
				t.Fatalf("missing store failure: %v", err)
			}
			if p := h.writer.state.rootProcess; p.allocated != (allocation{}) || p.startedChildren() != 0 {
				t.Fatal("writer spent a grant before receiving acknowledgement")
			}
			cfg.Store = store
			recovered := kernelRuntime(t, cfg)
			handle := controlValue(recovered.Recover(ctx, program, h.ID()))
			if output := controlValue(controlValue(handle.Await(ctx)).Output()); output != 1 {
				t.Fatalf("child exits = %d", output)
			}
			log := controlValue(recovered.History(ctx, h.ID()))
			replay := controlValue(restoreTree(ctx, recovered.config.ProgramResolver, program.Erase(), log))
			for _, p := range []*processState{handle.writer.state.rootProcess, replay.rootProcess} {
				if p.allocated != (allocation{Messages: 1}) || p.startedChildren() != 1 {
					t.Fatalf("unexpected grant %v for %d children", p.allocated, p.startedChildren())
				}
			}
		})
	}
}
