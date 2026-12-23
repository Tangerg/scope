package run

import (
	"context"
	"sync"
)

type writerRegistry struct {
	mu      sync.RWMutex
	writers map[ProcessID]*treeWriter
	claims  map[ProcessID]*rootClaim
	work    sync.WaitGroup
	closed  chan struct{}
}

type rootClaim struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (w *writerRegistry) lookup(root ProcessID) *treeWriter {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.writers[root]
}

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
			w.work.Add(1)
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
	defer w.work.Done()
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
	w.work.Go(func() {
		writer.run()
		if writer.rootExited() {
			w.remove(writer)
		}
	})
	return nil
}

func (w *writerRegistry) remove(writer *treeWriter) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.writers[writer.state.root] != writer {
		return false
	}
	delete(w.writers, writer.state.root)
	return true
}

func (w *writerRegistry) fence(root ProcessID, epoch Epoch) {
	if writer := w.lookup(root); writer != nil && writer.epoch() < epoch && w.remove(writer) {
		writer.stop(ErrEpochConflict)
	}
}

func (w *writerRegistry) close(ctx context.Context) error {
	w.mu.Lock()
	closed := w.closed
	if closed == nil {
		closed = make(chan struct{})
		w.closed = closed
		for _, claimed := range w.claims {
			claimed.cancel()
		}
		for _, writer := range w.writers {
			writer.stop(ErrClosed)
		}
		go func() {
			w.work.Wait()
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
