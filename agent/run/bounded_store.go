package run

import (
	"context"
	"fmt"
	"time"
)

// boundedStore is the only path from this package to the Host's Store. It bounds
// each call in time, contains its panics and admits what a read returns, so every
// projection above it folds entries it can trust.
type boundedStore struct {
	store   Store
	timeout time.Duration
}

// append outlives the caller's cancellation, because an append abandoned halfway
// leaves the writer not knowing what the log holds.
func (b boundedStore) append(ctx context.Context, batch Batch) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), b.timeout)
	defer cancel()
	return invokeCallbackErr("Store.Append", func() error { return b.store.Append(ctx, batch) })
}

func (b boundedStore) load(ctx context.Context, root ProcessID) (Log, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	type loaded struct {
		log   Log
		found bool
	}
	value, err := invokeCallback("Store.Load", func() (loaded, error) {
		log, found, err := b.store.Load(ctx, root)
		return loaded{log: log, found: found}, err
	})
	if err == nil && value.found && value.log.Root != root {
		return Log{}, false, fmt.Errorf("%w: the Store loaded %s for %s", ErrInvalidLog, value.log.Root, root)
	}
	return value.log, value.found, err
}

// scan visits root's entries after a position until visit reports that it
// reached what it looked for, and reports whether it did. Exhausting the Store's
// snapshot alone does not prove a bounded read complete.
func (b boundedStore) scan(ctx context.Context, root ProcessID, after LSN, visit func(Entry) (bool, error)) (bool, error) {
	if !root.IsRoot() {
		return false, ErrInvalidIdentity
	}
	ctx, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	return invokeCallback("Store.Read", func() (bool, error) {
		next := after + 1
		for entry, err := range b.store.Read(ctx, root, after) {
			if err != nil {
				return false, err
			}
			if err := entry.admitAt(root, next); err != nil {
				return false, err
			}
			next++
			if reached, err := visit(entry); err != nil || reached {
				return reached, err
			}
		}
		return false, nil
	})
}

// entries reads root's entries in (after, through]. A zero through reads to the
// head of the Store's snapshot.
func (b boundedStore) entries(ctx context.Context, root ProcessID, after, through LSN) ([]Entry, error) {
	var entries []Entry
	reached, err := b.scan(ctx, root, after, func(entry Entry) (bool, error) {
		entries = append(entries, entry)
		return entry.LSN == through, nil
	})
	if err != nil {
		return nil, err
	}
	if through != 0 && !reached {
		return nil, fmt.Errorf("%w: the Store ended before record %d", ErrInvalidLog, through)
	}
	return entries, nil
}

// committedState folds the recovery segment, the newest state any writer
// acknowledged.
func (b boundedStore) committedState(ctx context.Context, root ProcessID) (*treeState, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	log, found, err := b.load(ctx, root)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, ErrTreeNotFound
	}
	return log.fold(nil)
}

// history folds root's complete log through a position, zero for its head.
func (b boundedStore) history(ctx context.Context, root ProcessID, through LSN, visit func(Entry, Inbox) error) (Log, *treeState, error) {
	entries, err := b.entries(ctx, root, 0, through)
	if err != nil {
		return Log{}, nil, err
	}
	if len(entries) == 0 {
		return Log{}, nil, ErrTreeNotFound
	}
	history := Log{Root: root, Entries: entries}
	started, err := history.rootStarted()
	if err != nil {
		return Log{}, nil, err
	}
	// The scan already admitted each entry and its position.
	state := newTreeState(started)
	if err := state.advance(entries, visit); err != nil {
		return Log{}, nil, err
	}
	return history, state, nil
}

// receipts reads a process's admitted Signals from the recovery segment, or from
// history once reaping has removed the process from that segment, so an
// acknowledged delivery stays acknowledged for the life of the log. It also
// reports whether the process has exited.
func (b boundedStore) receipts(ctx context.Context, process ProcessID) (signalReceipts, bool, error) {
	state, err := b.committedState(ctx, process.Root())
	if err != nil {
		return signalReceipts{}, false, err
	}
	if live := state.lookup(process); live != nil {
		return live.receipts, live.exited(), nil
	}
	subtree, started, found := state.reapedSubtree(process)
	if !found {
		return signalReceipts{}, false, ErrProcessNotFound
	}
	receipts, err := b.reapedReceipts(ctx, process, subtree, started)
	return receipts, err == nil, err
}

// reapedReceipts reads history only across the lifetime of the reaped subtree
// that contains process: from its Spawned record to its Exited record.
func (b boundedStore) reapedReceipts(ctx context.Context, process, subtree ProcessID, started LSN) (signalReceipts, error) {
	var receipts signalReceipts
	found := false
	exited, err := b.scan(ctx, process.Root(), started-1, func(entry Entry) (bool, error) {
		if entry.LSN == started {
			start, ok := entry.Record.(Spawned)
			if !ok || start.Process != subtree {
				return false, ErrInvalidLog
			}
		}
		switch record := entry.Record.(type) {
		case Spawned:
			if record.Process == process {
				if found {
					return false, ErrInvalidLog
				}
				found = true
			}
		case SignalAdmitted:
			if record.Process == process {
				if !found {
					return false, ErrInvalidLog
				}
				if err := receipts.admit(record.Signal); err != nil {
					return false, entry.rejected(err)
				}
				receipts.add(record.Signal.receipt, 1)
			}
		case Exited:
			if record.Process == process {
				return true, nil
			}
			if record.Process == subtree {
				// Only a complete subtree can establish a descendant never started.
				if !found {
					return false, ErrProcessNotFound
				}
				return false, ErrInvalidLog
			}
		}
		return false, nil
	})
	if err != nil {
		return signalReceipts{}, err
	}
	if !found || !exited {
		return signalReceipts{}, ErrInvalidLog
	}
	return receipts, nil
}
