package cache

import (
	"context"
	"errors"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/Tangerg/scope/core/vector"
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
	entry       Entry
	squaredNorm float64
}

func (i indexedEntry) snapshot() Entry {
	entry := i.entry
	entry.Text = slices.Clone(entry.Text)
	entry.Vector = make(vector.Coordinates[float64], len(i.entry.Vector))
	norm := math.Sqrt(i.squaredNorm)
	for index, coordinate := range i.entry.Vector {
		entry.Vector[index] = coordinate / norm
	}
	return entry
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

func (m *Memory) Put(ctx context.Context, entry Entry) error {
	if err := m.validate(); err != nil {
		return err
	}
	if entry.Scope == "" || entry.ExpiresAt.IsZero() {
		return errors.New("rag/cache: invalid entry")
	}
	if _, err := entry.response(); err != nil {
		return err
	}
	direction, squaredNorm, err := scaledDirection(entry.Vector)
	if err != nil {
		return err
	}
	entry.Vector, entry.Text = direction, slices.Clone(entry.Text)
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	rows := m.scopes[entry.Scope]
	if len(rows) > 0 && len(m.entries[rows[0]].entry.Vector) != len(direction) {
		return errors.New("rag/cache: embedding dimensions changed")
	}
	m.insert(indexedEntry{entry: entry, squaredNorm: squaredNorm})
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
		scope := m.entries[slot].entry.Scope
		remaining := m.scopes[scope][1:]
		if len(remaining) == 0 {
			delete(m.scopes, scope)
		} else {
			m.scopes[scope] = remaining
		}
		m.entries[slot] = value
		m.oldest = (slot + 1) % m.capacity
	}
	scope := value.entry.Scope
	m.scopes[scope] = append(m.scopes[scope], slot)
}

// Nearest returns a detached unit vector. The latest insertion wins a tie.
func (m *Memory) Nearest(ctx context.Context, scope string, input vector.Coordinates[float64], now time.Time) (Entry, float64, bool, error) {
	if err := m.validate(); err != nil {
		return Entry{}, 0, false, err
	}
	query, squaredNorm, err := scaledDirection(input)
	if err != nil {
		return Entry{}, 0, false, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var best *indexedEntry
	var similarity float64
	for _, index := range slices.Backward(m.scopes[scope]) {
		if err := ctx.Err(); err != nil {
			return Entry{}, 0, false, err
		}
		stored := &m.entries[index]
		entry := &stored.entry
		if !now.Before(entry.ExpiresAt) {
			continue
		}
		if len(entry.Vector) != len(query) {
			return Entry{}, 0, false, errors.New("rag/cache: embedding dimensions changed")
		}
		dot := 0.
		for i, coordinate := range query {
			dot += coordinate * entry.Vector[i]
		}
		cosine := dot / math.Sqrt(squaredNorm*stored.squaredNorm)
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
	return best.snapshot(), max(-1, min(1, similarity)), true, nil
}

// Scaling bounds the squared norm to [1, dimension]. A single square root
// on the product avoids rounding each side of a perfect match separately.
func scaledDirection(input vector.Coordinates[float64]) (vector.Coordinates[float64], float64, error) {
	if err := input.Validate(); err != nil {
		return nil, 0, err
	}
	if err := input.ValidateDirection(); err != nil {
		return nil, 0, err
	}
	scale := 0.
	for _, coordinate := range input {
		scale = max(scale, math.Abs(coordinate))
	}
	output, squared := make(vector.Coordinates[float64], len(input)), 0.
	for index, coordinate := range input {
		output[index] = coordinate / scale
		squared += output[index] * output[index]
	}
	return output, squared, nil
}
