package run

import (
	"context"
	"sync"
)

// writerRegistry owns which trees one Runtime writes. At most one start or
// recovery claims a root at a time, and closing ends claims and writers alike.
// The zero value is an open, empty registry.
type writerRegistry struct {
	mu      sync.RWMutex
	writers map[ProcessID]*treeWriter
	claims  map[ProcessID]*rootClaim
	closed  chan struct{}
}

// rootClaim is held while a start or a recovery decides whether root gets a
// writer here.
type rootClaim struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (w *writerRegistry) lookup(root ProcessID) *treeWriter {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.writers[root]
}

// claim waits for any earlier claim of root to end. The returned context also
// ends when the registry closes; the caller must release the claim.
func (w *writerRegistry) claim(ctx context.Context, root ProcessID) (context.Context, func(), error) {
	if !root.IsRoot() {
		return nil, nil, ErrInvalidIdentity
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		w.mu.Lock()
		if w.closed != nil {
			w.mu.Unlock()
			return nil, nil, ErrClosed
		}
		earlier := w.claims[root]
		if earlier == nil {
			work, cancel := context.WithCancel(ctx)
			claimed := &rootClaim{cancel: cancel, done: make(chan struct{})}
			if w.claims == nil {
				w.claims = make(map[ProcessID]*rootClaim)
			}
			w.claims[root] = claimed
			w.mu.Unlock()
			return work, func() { w.release(root, claimed) }, nil
		}
		w.mu.Unlock()
		select {
		case <-earlier.done:
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}
}

func (w *writerRegistry) release(root ProcessID, claimed *rootClaim) {
	claimed.cancel()
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.claims, root)
	close(claimed.done)
}

func (w *writerRegistry) add(writer *treeWriter) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed != nil {
		return ErrClosed
	}
	if w.writers == nil {
		w.writers = make(map[ProcessID]*treeWriter)
	}
	w.writers[writer.state.root] = writer
	return nil
}

// remove drops writer unless a recovering writer has replaced it.
func (w *writerRegistry) remove(writer *treeWriter) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.writers[writer.state.root] != writer {
		return false
	}
	delete(w.writers, writer.state.root)
	return true
}

// close stops every writer and claim once and waits for them to end. A stopped
// writer stays registered until it is removed.
func (w *writerRegistry) close(ctx context.Context) error {
	w.mu.Lock()
	closed := w.closed
	if closed == nil {
		closed = make(chan struct{})
		w.closed = closed
		var pending []<-chan struct{}
		for _, claimed := range w.claims {
			claimed.cancel()
			pending = append(pending, claimed.done)
		}
		for _, writer := range w.writers {
			writer.stop()
			pending = append(pending, writer.done)
		}
		go func() {
			for _, done := range pending {
				<-done
			}
			close(closed)
		}()
	}
	w.mu.Unlock()
	select {
	case <-closed:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
