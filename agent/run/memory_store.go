package run

import (
	"context"
	"iter"
	"slices"
	"sync"
)

// MemoryStore keeps each tree's log for the lifetime of the store value. It
// implements the complete Store contract, so it is a faithful stand-in for a
// durable backend in tests and single-process hosts.
type MemoryStore struct {
	mu   sync.Mutex
	logs map[ProcessID]*memoryLog
}

func NewMemoryStore() *MemoryStore { return &MemoryStore{logs: make(map[ProcessID]*memoryLog)} }

func (m *MemoryStore) Append(ctx context.Context, batch Batch) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	if stream := m.logs[batch.root]; stream != nil {
		m.mu.Unlock()
		return stream.append(ctx, batch)
	}
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, _, err := batch.Admit(0, 0, nil); err != nil {
		return err
	}
	if m.logs == nil {
		m.logs = make(map[ProcessID]*memoryLog)
	}
	stream := &memoryLog{}
	stream.extend(batch)
	m.logs[batch.root] = stream
	return nil
}

func (m *MemoryStore) Load(ctx context.Context, root ProcessID) (Log, bool, error) {
	stream, err := m.existing(ctx, root)
	if err != nil || stream == nil {
		return Log{}, false, err
	}
	return Log{Root: root, Entries: cloneEntries(stream.cut())}, true, nil
}

func (m *MemoryStore) Read(ctx context.Context, root ProcessID, after LSN) iter.Seq2[Entry, error] {
	return func(yield func(Entry, error) bool) {
		stream, err := m.existing(ctx, root)
		if err != nil {
			yield(Entry{}, err)
			return
		}
		if stream == nil {
			return
		}
		for _, entry := range stream.after(after) {
			if err := ctx.Err(); err != nil {
				yield(Entry{}, err)
				return
			}
			if !yield(entry.detached(), nil) {
				return
			}
		}
	}
}

func (m *MemoryStore) existing(ctx context.Context, root ProcessID) (*memoryLog, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !root.IsRoot() {
		return nil, ErrInvalidIdentity
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.logs[root], nil
}

type memoryLog struct {
	mu      sync.Mutex
	entries []Entry
	// checkpoint indexes the newest Checkpoint entry so Load never scans history.
	checkpoint int
}

func (m *memoryLog) append(ctx context.Context, batch Batch) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	head := LSN(len(m.entries))
	var existing []EncodedEntry
	if batch.after < head && batch.Head() <= head {
		// Keep only typed facts in memory. A retry is the only operation
		// that needs the committed records' byte representation.
		stored := m.entries[batch.after:batch.Head()]
		existing = make([]EncodedEntry, len(stored))
		for i, entry := range stored {
			wire, err := entry.encoded()
			if err != nil {
				return err
			}
			existing[i] = wire
		}
	}
	_, duplicate, err := batch.Admit(m.entries[len(m.entries)-1].Epoch, head, existing)
	if err != nil || duplicate {
		return err
	}
	m.extend(batch)
	return nil
}

func (m *memoryLog) extend(batch Batch) {
	m.entries = slices.Grow(m.entries, len(batch.entries))
	for _, entry := range batch.entries {
		if _, checkpoint := entry.Record.(Checkpoint); checkpoint {
			m.checkpoint = len(m.entries)
		}
		m.entries = append(m.entries, entry.Entry)
	}
}

func (m *memoryLog) cut() []Entry {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.entries[m.checkpoint:len(m.entries):len(m.entries)]
}

func (m *memoryLog) after(position LSN) []Entry {
	m.mu.Lock()
	defer m.mu.Unlock()
	if position >= LSN(len(m.entries)) {
		return nil
	}
	// Append freezes records and never changes the committed prefix. A fixed
	// slice keeps one read's head without copying entries it may never consume.
	return m.entries[position:len(m.entries):len(m.entries)]
}
