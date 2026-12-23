package run

import (
	"context"
	"fmt"
	"time"
)

const openEnded LSN = 0

type boundedStore struct {
	store   Store
	timeout time.Duration
	writers *writerRegistry
}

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
	if err != nil || !value.found {
		return Log{}, false, err
	}
	if value.log.Root != root {
		return Log{}, false, fmt.Errorf("%w: the Store loaded %s for %s", ErrInvalidLog, value.log.Root, root)
	}
	b.writers.fence(root, value.log.Epoch())
	return value.log, true, nil
}

func (b boundedStore) scan(ctx context.Context, root ProcessID, after LSN, visit func(Entry) (reached bool, err error)) (bool, error) {
	if !root.IsRoot() {
		return false, ErrInvalidIdentity
	}
	ctx, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	var epoch Epoch
	reached, err := invokeCallback("Store.Read", func() (bool, error) {
		next := after + 1
		for entry, err := range b.store.Read(ctx, root, after) {
			if err != nil {
				return false, err
			}
			if err := entry.admitAt(root, next); err != nil {
				return false, err
			}
			epoch = entry.Epoch
			next++
			if reached, err := visit(entry); err != nil || reached {
				return reached, err
			}
		}
		return false, nil
	})
	b.writers.fence(root, epoch)
	return reached, err
}

func (b boundedStore) entries(ctx context.Context, root ProcessID, after, through LSN) ([]Entry, error) {
	var entries []Entry
	reached, err := b.scan(ctx, root, after, func(entry Entry) (bool, error) {
		entries = append(entries, entry)
		return entry.LSN == through, nil
	})
	if err != nil {
		return nil, err
	}
	if through != openEnded && !reached {
		return nil, fmt.Errorf("%w: the Store ended before record %d", ErrInvalidLog, through)
	}
	return entries, nil
}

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
	state := newTreeState(started)
	if err := state.advance(entries, visit); err != nil {
		return Log{}, nil, err
	}
	return history, state, nil
}

func (b boundedStore) receipts(ctx context.Context, process ProcessID) (receipts signalReceipts, exited bool, err error) {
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
	receipts, err = b.reapedReceipts(ctx, process, subtree, started)
	return receipts, err == nil, err
}

func (b boundedStore) reapedReceipts(ctx context.Context, process, subtree ProcessID, started LSN) (signalReceipts, error) {
	var receipts signalReceipts
	spawned := false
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
				if spawned {
					return false, ErrInvalidLog
				}
				spawned = true
			}
		case SignalAdmitted:
			if record.Process == process {
				if !spawned {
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
				if !spawned {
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
	if !spawned || !exited {
		return signalReceipts{}, ErrInvalidLog
	}
	return receipts, nil
}
