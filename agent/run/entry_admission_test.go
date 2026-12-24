package run

import (
	"errors"
	"slices"
	"testing"
)

func TestEntryValidationPreservesTheZeroEpochRootStart(t *testing.T) {
	log := integrityInitialLog(t)
	if log.Entries[0].Epoch != 0 {
		t.Fatal("fixture lost the root start's pre-activation epoch")
	}
	for _, entry := range log.Entries {
		if err := entry.ValidateFor(log.Root); err != nil {
			t.Fatalf("valid entry rejected: position=%d epoch=%d error=%v", entry.LSN, entry.Epoch, err)
		}
	}
	foreign := must(ParseProcessID("foreign-tree"))
	child := must(log.Root.Child(must(ParseChildKey("child"))))
	for _, test := range []struct {
		name  string
		root  ProcessID
		entry Entry
	}{
		{"missing root", ProcessID{}, log.Entries[0]},
		{"non-root owner", child, log.Entries[0]},
		{"foreign root", foreign, log.Entries[0]},
		{"zero position", log.Root, Entry{Epoch: 1, Record: newActivation()}},
		{"missing record", log.Root, Entry{LSN: 1}},
		{"invalid record", log.Root, Entry{LSN: 1, Record: Stepped{}}},
		{"pointer record", log.Root, Entry{LSN: 1, Record: new(newActivation())}},
		{"foreign variant", log.Root, Entry{LSN: 1, Record: foreignIntegrityRecord{}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := test.entry.ValidateFor(test.root); !errors.Is(err, ErrInvalidLog) {
				t.Fatalf("invalid entry acquired membership: %v", err)
			}
		})
	}
}

func TestCheckpointMembershipHasOneEntryBoundary(t *testing.T) {
	log := integrityInitialLog(t)
	started := log.Entries[0].Record.(Started)
	checkpoint := Checkpoint{StartedProcesses: 1, Processes: []ProcessCheckpoint{{Started: started}}}
	entry := Entry{LSN: log.Head() + 1, Epoch: log.Epoch(), Record: checkpoint}
	if err := entry.ValidateFor(log.Root); err != nil {
		t.Fatalf("valid checkpoint rejected: %v", err)
	}
	if checkpoint.process() != log.Root || (Checkpoint{}).process().Valid() {
		t.Fatal("checkpoint membership was not derived from its process facts")
	}
	foreignStarted := started
	foreignStarted.Process = must(ParseProcessID("foreign-tree"))
	foreign := Checkpoint{StartedProcesses: 1, Processes: []ProcessCheckpoint{{Started: foreignStarted}}}
	if _, _, err := EncodeRecord(foreign); err != nil {
		t.Fatal("foreign checkpoint is not structurally valid", err)
	}
	mixed := Checkpoint{StartedProcesses: 2, Processes: append(slices.Clone(checkpoint.Processes), foreign.Processes...)}
	slices.SortFunc(mixed.Processes, func(left, right ProcessCheckpoint) int { return left.Started.Process.compare(right.Started.Process) })
	for _, test := range []struct {
		name       string
		checkpoint Checkpoint
	}{
		{"foreign tree", foreign},
		{"mixed trees", mixed},
	} {
		t.Run(test.name, func(t *testing.T) {
			candidate := entry
			candidate.Record = test.checkpoint
			if err := candidate.ValidateFor(log.Root); !errors.Is(err, ErrInvalidLog) {
				t.Fatal("entry admitted foreign process facts", err)
			}
			if _, err := NewBatch(log.Root, log.Epoch(), log.Head(), test.checkpoint); !errors.Is(err, ErrInvalidLog) {
				t.Fatal("batch admitted foreign process facts", err)
			}
			if err := integrityAppend(log, test.checkpoint).Validate(); !errors.Is(err, ErrInvalidLog) {
				t.Fatal("complete history admitted foreign process facts", err)
			}
			store := &integrityStore{log: Log{Root: log.Root, Entries: []Entry{candidate}}}
			runtime, _ := integrityRuntime(t, store)
			visited := false
			_, err := runtime.store.scan(t.Context(), log.Root, log.Head(), func(Entry) (bool, error) {
				visited = true
				return false, nil
			})
			if !errors.Is(err, ErrInvalidLog) || visited {
				t.Fatal("runtime observation projected foreign process facts", err)
			}
		})
	}
}

func TestCheckpointCannotSubstituteForTreeCreation(t *testing.T) {
	history := integrityInitialLog(t)
	started := history.Entries[0].Record.(Started)
	checkpoint := Checkpoint{StartedProcesses: 1, Processes: []ProcessCheckpoint{{Started: started}}}
	for _, sample := range []struct {
		name     string
		position LSN
		epoch    Epoch
	}{{"root start", 1, 1}, {"first activation", 2, 1}, {"unreachable writer", 3, 2}} {
		t.Run(sample.name, func(t *testing.T) {
			entry := Entry{LSN: sample.position, Epoch: sample.epoch, Record: checkpoint}
			cut := Log{Root: history.Root, Entries: []Entry{entry}}
			if cut.Complete() {
				t.Error("checkpoint advertised a complete history")
			}
			if err := entry.ValidateFor(history.Root); !errors.Is(err, ErrInvalidLog) {
				t.Errorf("admitted impossible checkpoint coordinate: %v", err)
			}
			if err := cut.Validate(); !errors.Is(err, ErrInvalidLog) {
				t.Errorf("accepted impossible recovery segment: %v", err)
			}
			if _, err := cut.Usage(); !errors.Is(err, ErrInvalidLog) {
				t.Errorf("certified usage of an impossible history: %v", err)
			}
			store := &integrityStore{log: cut}
			runtime, program := integrityRuntime(t, store)
			if _, err := runtime.Recover(t.Context(), program, history.Root); !errors.Is(err, ErrInvalidLog) || store.appends != 0 {
				t.Errorf("recovered an impossible cut: appends=%d err=%v", store.appends, err)
			}
		})
	}
	legal := Log{Root: history.Root, Entries: []Entry{{LSN: 3, Epoch: 1, Record: checkpoint}}}
	if err := legal.Validate(); err != nil || legal.Complete() {
		t.Fatalf("earliest possible recovery segment: complete=%v err=%v", legal.Complete(), err)
	}
}

func TestAppendAndEntryEnforceTheSameCreationCoordinates(t *testing.T) {
	log := integrityInitialLog(t)
	started := log.Entries[0].Record.(Started)
	for _, sample := range []struct {
		epoch  Epoch
		after  LSN
		record Record
	}{
		{0, 1, newActivation()},
		{1, 2, started},
		{0, 2, newActivation()},
	} {
		if _, err := NewBatch(log.Root, sample.epoch, sample.after, sample.record); !errors.Is(err, ErrInvalidLog) {
			t.Errorf("admitted misplaced tree creation: %+v err=%v", sample, err)
		}
	}
}
