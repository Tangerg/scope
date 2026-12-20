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

// Memory retains up to capacity entries in insertion order. Each scope uses
// a consistent embedding space. It uses exact cosine comparison.
// Construct it with [NewMemory] to set a positive capacity.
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

// All retained rows in a scope have one width. Expiry only makes a row
// ineligible for a hit. FIFO eviction releases the last binding.
func (m *Memory) rows(scope string, direction Direction) ([]int, error) {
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
	if _, err := m.rows(entry.scope, direction); err != nil {
		return err
	}
	m.insert(indexedEntry{entry: entry, direction: direction})
	return nil
}

// Global FIFO order is also FIFO within each scope. Reusing the oldest slot
// removes only the first position from that scope, without moving any entries.
func (m *Memory) insert(value indexedEntry) {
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

// Nearest returns the most similar unexpired answer. The latest insertion wins a tie.
func (m *Memory) Nearest(ctx context.Context, scope string, query Direction, now time.Time) (Entry, float64, bool, error) {
	if err := m.validate(); err != nil {
		return Entry{}, 0, false, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	rows, err := m.rows(scope, query)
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
