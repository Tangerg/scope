package run

import (
	"context"
	"errors"
	"fmt"
	"iter"
)

var (
	ErrInvalidLog           = errors.New("run: invalid log")
	ErrCommitConflict       = errors.New("run: log position conflict")
	ErrEpochConflict        = errors.New("run: writer epoch conflict")
	ErrNondeterministicStep = errors.New("run: replayed step differs from committed transition")
)

// Store owns one append-only log per root tree. Recovery and history are
// separate reads so neither pays for the other's range: Load skips the prefix
// covered by the newest checkpoint, and Read is incremental. A batch shares
// values with its caller and a returned entry with its reader, so a Store that
// retains records in memory keeps them through Batch.Clone and Entry.Clone.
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
	return len(l.Entries) > 0 && l.Root.Valid() && l.Root.Depth() == 0 && l.Entries[0].startsTree(l.Root)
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
	if len(l.Entries) == 0 {
		return Started{}, ErrInvalidLog
	}
	switch first := l.Entries[0].Record.(type) {
	case Started:
		if first.Process == l.Root {
			return first, nil
		}
	case Checkpoint:
		if len(first.Processes) > 0 && first.Processes[0].Started.Process == l.Root {
			return first.Processes[0].Started, nil
		}
	}
	return Started{}, ErrInvalidLog
}

// base is the state a Log starts from: the tree its leading Checkpoint
// materialized, or an empty tree when the Log begins with the tree's Start.
func (l Log) base() (*treeState, []Entry, error) {
	if err := l.validateEnvelope(); err != nil {
		return nil, nil, err
	}
	first := l.Entries[0]
	if checkpoint, ok := first.Record.(Checkpoint); ok {
		state, err := checkpoint.tree(l.Root, first)
		return state, l.Entries[1:], err
	}
	return newTreeState(l.Root), l.Entries, nil
}

// validateEnvelope checks the coordinates every segment shares: contiguous
// positions, monotonic epochs, one root, and resolved record limits. A segment
// begins either at the tree's Start or at a Checkpoint.
func (l Log) validateEnvelope() error {
	started, err := l.rootStarted()
	if err != nil {
		return err
	}
	first := l.Entries[0]
	if _, isStart := first.Record.(Started); isStart && len(l.Entries) < 2 {
		return ErrInvalidLog
	}
	epoch := first.Epoch
	for index, entry := range l.Entries {
		if err := entry.ValidateFor(l.Root); err != nil {
			return err
		}
		if entry.LSN != first.LSN+LSN(index) {
			return ErrInvalidLog
		}
		if err := entry.admitAfter(epoch, started.Limits); err != nil {
			return err
		}
		epoch = entry.Epoch
	}
	return nil
}

func (l Log) Clone() (Log, error) {
	if err := l.Validate(); err != nil {
		return Log{}, err
	}
	entries, err := cloneEntries(l.Entries)
	if err != nil {
		return Log{}, err
	}
	return Log{Root: l.Root, Entries: entries}, nil
}

// Walk visits each committed entry and returns the final root inspection.
// A Step's visitor receives the messages it consumed in inbox order. Other
// records consume none. A visitor may stop the walk by returning an error.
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
		if err := visit(l.Entries[0], nil); err != nil {
			return nil, err
		}
	}
	for _, entry := range rest {
		consumed, err := state.apply(entry)
		if err != nil {
			return nil, err
		}
		if visit != nil {
			if err := visit(entry, consumed); err != nil {
				return nil, err
			}
		}
	}
	if err := state.validateBoundary(); err != nil {
		return nil, err
	}
	return state, nil
}

// Fold is one tree's log folded through its head. Advance applies only the
// entries a later read of the same log adds, so a reader that re-reads a growing
// log pays for its new entries instead of the whole history. The zero Fold is
// empty. A Fold is not safe for concurrent use.
type Fold struct {
	state *treeState
}

// Advance applies the entries of log after the Fold's head, calling visit for
// each as Walk does. An empty Fold folds log from its base. Otherwise log must
// belong to the same tree and contain the Fold's head, so it may begin at a later
// Checkpoint. An error empties the Fold; state that visit accumulated must be
// rebuilt from a later Advance.
func (f *Fold) Advance(log Log, visit func(Entry, Inbox) error) error {
	state, err := f.advance(log, visit)
	f.state = state
	return err
}

func (f *Fold) advance(log Log, visit func(Entry, Inbox) error) (*treeState, error) {
	if f.state == nil {
		return log.fold(visit)
	}
	state := f.state
	if log.Root != state.root || len(log.Entries) == 0 {
		return nil, ErrInvalidLog
	}
	first := log.Entries[0].LSN
	if first > state.head || log.Head() < state.head || log.Entries[state.head-first].Epoch != state.epoch {
		return nil, ErrInvalidLog
	}
	for _, entry := range log.Entries[state.head-first+1:] {
		if err := entry.ValidateFor(log.Root); err != nil {
			return nil, err
		}
		if err := entry.admitAfter(state.epoch, state.limits); err != nil {
			return nil, err
		}
		consumed, err := state.apply(entry)
		if err != nil {
			return nil, err
		}
		if visit != nil {
			if err := visit(entry, consumed); err != nil {
				return nil, err
			}
		}
	}
	if err := state.validateBoundary(); err != nil {
		return nil, err
	}
	return state, nil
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
// processes. A recovery cut cannot certify the tree's historical total.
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
