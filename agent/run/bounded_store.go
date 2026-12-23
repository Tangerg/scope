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

func (b boundedStore) process(ctx context.Context, id ProcessID) (committedProcess, error) {
	state, err := b.committedState(ctx, id.Root())
	if err != nil {
		return committedProcess{}, err
	}
	if retained := state.lookup(id); retained != nil {
		return committedProcess{retained: retained, limits: state.limits, receipts: retained.receipts, result: retained.result()}, nil
	}
	subtree, spawnLSN, reaped := state.reapedSubtree(id)
	if !reaped {
		return committedProcess{}, ErrProcessNotFound
	}
	process := reapedProcess{id: id, subtree: subtree, spawnLSN: spawnLSN}
	exited, err := b.scan(ctx, id.Root(), spawnLSN-1, process.replay)
	if err != nil {
		return committedProcess{}, err
	}
	if !exited {
		return committedProcess{}, ErrInvalidLog
	}
	return committedProcess{receipts: process.receipts, result: process.result}, nil
}
