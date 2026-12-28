package cache

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/Tangerg/scope/core/vector"
	"github.com/Tangerg/scope/core/vectorstore"
)

// Memory is an [Index] in process memory. When it is full, a new entry replaces
// the oldest one. All directions of a scope have the same width. The zero value
// is invalid. Memory is safe for concurrent use.
type Memory struct {
	mu       sync.RWMutex
	capacity int
	entries  []indexedEntry
	oldest   int
	scopes   map[string][]int
}

type indexedEntry struct {
	direction Direction
	entry     Entry
}

func NewMemory(capacity int) (*Memory, error) {
	index := &Memory{capacity: capacity, scopes: make(map[string][]int)}
	if err := index.validate(); err != nil {
		return nil, err
	}
	return index, nil
}

func (m *Memory) validate() error {
	if m == nil || m.capacity <= 0 {
		return errors.New("rag/cache: positive index capacity required")
	}
	return nil
}

func (m *Memory) rowsLocked(scope string, direction Direction) ([]int, error) {
	if scope == "" {
		return nil, errors.New("rag/cache: missing scope")
	}
	if len(direction.scaled) == 0 {
		return nil, vector.ErrInvalidCoordinates
	}
	rows := m.scopes[scope]
	if len(rows) == 0 {
		return nil, nil
	}
	width := len(m.entries[rows[0]].direction.scaled)
	return rows, vectorstore.RequireWidth(direction.scaled, width)
}

func (m *Memory) Put(ctx context.Context, direction Direction, entry Entry) error {
	if err := m.validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := m.rowsLocked(entry.scope, direction); err != nil {
		return err
	}
	m.insertLocked(indexedEntry{entry: entry, direction: direction})
	return nil
}

func (m *Memory) insertLocked(value indexedEntry) {
	slot := len(m.entries)
	if slot < m.capacity {
		m.entries = append(m.entries, value)
	} else {
		slot = m.oldest
		scope := m.entries[slot].entry.scope
		remaining := m.scopes[scope][1:]
		if len(remaining) == 0 {
			delete(m.scopes, scope)
		} else {
			m.scopes[scope] = remaining
		}
		m.entries[slot] = value
		m.oldest = (slot + 1) % m.capacity
	}
	scope := value.entry.scope
	m.scopes[scope] = append(m.scopes[scope], slot)
}

// Nearest compares query with every entry of scope. Of equally similar entries
// it returns the newest.
func (m *Memory) Nearest(ctx context.Context, scope string, query Direction, now time.Time) (Entry, float64, bool, error) {
	if err := m.validate(); err != nil {
		return Entry{}, 0, false, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	rows, err := m.rowsLocked(scope, query)
	if err != nil {
		return Entry{}, 0, false, err
	}
	var best *indexedEntry
	var similarity float64
	for _, index := range slices.Backward(rows) {
		if err := ctx.Err(); err != nil {
			return Entry{}, 0, false, err
		}
		stored := &m.entries[index]
		if !now.Before(stored.entry.expiresAt) {
			continue
		}
		cosine := query.cosine(stored.direction)
		if best == nil || cosine > similarity {
			best, similarity = stored, cosine
			if cosine >= 1 {
				break
			}
		}
	}
	if err := ctx.Err(); err != nil || best == nil {
		return Entry{}, 0, false, err
	}
	return best.entry, max(-1, min(1, similarity)), true, nil
}
