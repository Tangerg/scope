package run

import (
	"context"
	"errors"
	"fmt"
	"iter"
)

var (
	ErrInvalidLog           = errors.New("run: invalid log")
	ErrPositionConflict     = errors.New("run: log position conflict")
	ErrEpochConflict        = errors.New("run: writer epoch conflict")
	ErrNondeterministicStep = errors.New("run: replayed step differs from committed transition")
)

// Store keeps one append-only log for each tree. It may keep the Batch it is
// given. The caller owns what Load and Read return.
type Store interface {
	// Append adds batch to its log if [Batch.Admit] allows it. The check and
	// the append are one atomic operation.
	Append(ctx context.Context, batch Batch) error
	// Load returns the newest Checkpoint and every entry after it, or the whole
	// log if it has none. It returns false for an unknown tree.
	Load(ctx context.Context, root ProcessID) (Log, bool, error)
	// Read yields the entries after position after, in order, from one
	// consistent snapshot of the log.
	Read(ctx context.Context, root ProcessID, after LSN) iter.Seq2[Entry, error]
}

// Log is a contiguous part of the log of one tree. It starts at the root's
// Started or at a Checkpoint.
type Log struct {
	Root    ProcessID `json:"root"`
	Entries []Entry   `json:"entries"`
}

// Complete reports whether the log starts at the root's Started.
func (l Log) Complete() bool {
	return len(l.Entries) > 0 && l.Root.IsRoot() && l.Entries[0].startsTree(l.Root)
}

func (l Log) Head() LSN {
	if len(l.Entries) == 0 {
		return 0
	}
	return l.Entries[len(l.Entries)-1].LSN
}

func (l Log) Epoch() Epoch {
	if len(l.Entries) == 0 {
		return 0
	}
	return l.Entries[len(l.Entries)-1].Epoch
}

func (l Log) rootStarted() (Started, error) {
	if !l.Root.IsRoot() || len(l.Entries) == 0 {
		return Started{}, ErrInvalidLog
	}
	switch first := l.Entries[0].Record.(type) {
	case Started:
		if first.Process == l.Root && len(l.Entries) >= 2 {
			return first, nil
		}
	case Checkpoint:
		if len(first.Processes) > 0 && first.Processes[0].Started.Process == l.Root {
			return first.Processes[0].Started, nil
		}
	}
	return Started{}, ErrInvalidLog
}

func (l Log) confirmStart(intent Digest) error {
	started, err := l.rootStarted()
	if err != nil {
		return err
	}
	accepted, err := started.IntentDigest()
	if err != nil {
		return err
	}
	if accepted != intent {
		return &StartConflictError{Root: l.Root, Intent: accepted}
	}
	return nil
}

func (l Log) base() (*treeState, []Entry, error) {
	started, err := l.rootStarted()
	if err != nil {
		return nil, nil, err
	}
	first := l.Entries[0]
	epoch := first.Epoch
	for index, entry := range l.Entries {
		if err := entry.admitAt(l.Root, first.LSN+LSN(index)); err != nil {
			return nil, nil, err
		}
		if err := entry.admitAfter(epoch); err != nil {
			return nil, nil, err
		}
		epoch = entry.Epoch
	}
	if checkpoint, ok := first.Record.(Checkpoint); ok {
		state, err := checkpoint.tree(first.LSN, first.Epoch)
		return state, l.Entries[1:], err
	}
	return newTreeState(started), l.Entries, nil
}

func (l Log) Clone() (Log, error) {
	if err := l.Validate(); err != nil {
		return Log{}, err
	}
	return Log{Root: l.Root, Entries: cloneEntries(l.Entries)}, nil
}

// Walk calls visit for each entry and returns the final state of the root. The
// Inbox holds what the Step of a Stepped consumed, and is empty for any other
// record. Discard the results of visit if Walk returns an error, because a
// later entry can prove the log invalid.
func (l Log) Walk(visit func(Entry, Inbox) error) (ProcessInspection, error) {
	state, err := l.fold(visit)
	if err != nil {
		return ProcessInspection{}, err
	}
	return state.rootProcess.inspect(state.epoch), nil
}

func (l Log) fold(visit func(Entry, Inbox) error) (*treeState, error) {
	state, rest, err := l.base()
	if err != nil {
		return nil, err
	}
	if _, checkpoint := l.Entries[0].Record.(Checkpoint); checkpoint && visit != nil {
		if err := visit(l.Entries[0], Inbox{}); err != nil {
			return nil, err
		}
	}
	if err := state.foldAll(rest, visit); err != nil {
		return nil, err
	}
	return state, nil
}

// Fold reads the log of one tree incrementally. It is not safe for concurrent
// use.
type Fold struct {
	state *treeState
	store boundedStore
}

// Advance calls visit, as Log.Walk does, for the entries committed since the
// last call. After an error the Fold cannot advance again.
func (f *Fold) Advance(ctx context.Context, visit func(Entry, Inbox) error) error {
	if f.state == nil {
		return ErrInvalidLog
	}
	entries, err := f.store.entries(ctx, f.state.root, f.state.head, openEnded)
	if err == nil {
		err = f.state.advance(entries, visit)
	}
	if err != nil {
		*f = Fold{}
	}
	return err
}

// Head returns the position of the last entry read, or zero.
func (f *Fold) Head() LSN {
	if f.state == nil {
		return 0
	}
	return f.state.head
}

// Inspect returns the state of the tree after the last entry read.
func (f *Fold) Inspect() (TreeInspection, error) {
	if f.state == nil {
		return TreeInspection{}, ErrInvalidLog
	}
	return f.state.inspect(), nil
}

func (l Log) Inspect() (TreeInspection, error) {
	state, err := l.fold(nil)
	if err != nil {
		return TreeInspection{}, err
	}
	return state.inspect(), nil
}

// Usage returns the usage of the whole tree. The log must be Complete, because
// a Checkpoint omits the usage of children that have left the tree.
func (l Log) Usage() (Usage, error) {
	if err := l.Validate(); err != nil {
		return Usage{}, err
	}
	if !l.Complete() {
		return Usage{}, fmt.Errorf("%w: usage requires history from the tree start", ErrInvalidLog)
	}
	var usage Usage
	for _, entry := range l.Entries {
		var err error
		usage, err = usage.AddRecord(entry.Record)
		if err != nil {
			return Usage{}, err
		}
	}
	return usage, nil
}

func (l Log) Validate() error {
	_, err := l.fold(nil)
	return err
}
