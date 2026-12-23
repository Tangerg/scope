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

// Store owns one append-only log per root tree. Recovery and history are
// separate reads so neither pays for the other's range: Load skips the prefix
// covered by the newest checkpoint, and Read is incremental. An immutable
// Batch may be retained directly. Load and Read return caller-owned entries.
type Store interface {
	// Append is the only operation that advances a tree. It must atomically
	// compare the writer Epoch and the head position before extending the log,
	// and acknowledge a byte-identical retry of an applied batch.
	Append(ctx context.Context, batch Batch) error
	// Load returns the recovery segment: the newest Checkpoint entry and every
	// entry after it, or the whole log when it holds no Checkpoint.
	Load(ctx context.Context, root ProcessID) (Log, bool, error)
	// Read yields the committed entries after position in order. It reads one
	// consistent snapshot and ends at that snapshot's head.
	Read(ctx context.Context, root ProcessID, after LSN) iter.Seq2[Entry, error]
}

// Log is a contiguous segment of one tree's log that begins at the tree's
// Start or at a Checkpoint, so it can be folded without what precedes it.
type Log struct {
	Root    ProcessID `json:"root"`
	Entries []Entry   `json:"entries"`
}

// Complete reports whether the log begins at the tree's Start rather than at a
// Checkpoint, which history projections require.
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
	state, err := l.fold(nil)
	if err != nil {
		return err
	}
	accepted, err := state.rootProcess.started.IntentDigest()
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
		if err := entry.admitAfter(epoch, started.Limits); err != nil {
			return nil, nil, err
		}
		if index == 0 {
			first = entry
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

// Walk visits each committed entry and returns the final root inspection.
// A Step's visitor receives what the Step consumed. Other records consume
// nothing. A visitor may stop the walk by returning an error.
// Use accumulated results only after Walk succeeds: a later entry can
// invalidate the segment.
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

// Fold follows one append-only history. It is bound to one Store and
// tree for its lifetime. Detached Logs cannot prove a common prefix and
// are read independently with Log.Walk. A Fold is not safe for concurrent use.
type Fold struct {
	state *treeState
	store boundedStore
}

// Advance visits only entries committed since the previous successful read.
// As with Log.Walk, discard accumulated results on error. A failed Fold
// cannot be advanced again.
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

// Head is the position of the last applied entry, zero for an empty Fold.
func (f *Fold) Head() LSN {
	if f.state == nil {
		return 0
	}
	return f.state.head
}

// Inspect projects the folded tree as Log.Inspect would project the same log.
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

// Usage requires the complete prefix because checkpoints omit reaped
// processes. A recovery segment cannot certify the tree's historical total.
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
