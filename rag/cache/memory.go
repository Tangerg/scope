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
type Memory struct {
	mu       sync.RWMutex
	capacity int
	entries  []Entry
}

func NewMemory(capacity int) (*Memory, error) {
	if capacity <= 0 {
		return nil, errors.New("rag/cache: positive index capacity required")
	}
	return &Memory{capacity: capacity}, nil
}

func (m *Memory) Put(ctx context.Context, entry Entry) error {
	if entry.Scope == "" || entry.ExpiresAt.IsZero() {
		return errors.New("rag/cache: invalid entry")
	}
	if _, err := entry.response(); err != nil {
		return err
	}
	normalized, err := normalized(entry.Vector)
	if err != nil {
		return err
	}
	entry.Vector, entry.Text = normalized, slices.Clone(entry.Text)
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, stored := range m.entries {
		if stored.Scope == entry.Scope && len(stored.Vector) != len(normalized) {
			return errors.New("rag/cache: embedding dimensions changed")
		}
	}
	if len(m.entries) == m.capacity {
		m.entries = slices.Delete(m.entries, 0, 1)
	}
	m.entries = append(m.entries, entry)
	return nil
}

func (m *Memory) Nearest(ctx context.Context, scope string, input vector.Coordinates[float64], now time.Time) (Entry, float64, bool, error) {
	query, err := normalized(input)
	if err != nil {
		return Entry{}, 0, false, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	best, similarity := -1, -2.
	for index := range m.entries {
		if err := ctx.Err(); err != nil {
			return Entry{}, 0, false, err
		}
		entry := &m.entries[index]
		if entry.Scope != scope || !now.Before(entry.ExpiresAt) {
			continue
		}
		if len(entry.Vector) != len(query) {
			return Entry{}, 0, false, errors.New("rag/cache: embedding dimensions changed")
		}
		dot := 0.
		for i, coordinate := range query {
			dot += coordinate * entry.Vector[i]
		}
		if dot >= similarity {
			best, similarity = index, dot
		}
	}
	if best < 0 {
		return Entry{}, 0, false, ctx.Err()
	}
	entry := m.entries[best]
	entry.Vector, entry.Text = slices.Clone(entry.Vector), slices.Clone(entry.Text)
	return entry, max(-1, min(1, similarity)), true, nil
}

func normalized(input vector.Coordinates[float64]) (vector.Coordinates[float64], error) {
	if err := input.Validate(); err != nil {
		return nil, err
	}
	if err := input.ValidateDirection(); err != nil {
		return nil, err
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
	norm := math.Sqrt(squared)
	for index := range output {
		output[index] /= norm
	}
	return output, nil
}
