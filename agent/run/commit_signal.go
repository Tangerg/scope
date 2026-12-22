package run

import "sync"

type commitSignal struct {
	mu      sync.Mutex
	awaited chan struct{}
	closed  bool
}

func (c *commitSignal) next() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.awaited == nil && !c.closed {
		c.awaited = make(chan struct{})
	}
	return c.awaited
}

func (c *commitSignal) notify() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.wake()
}

func (c *commitSignal) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	c.wake()
}

func (c *commitSignal) wake() {
	if c.awaited != nil {
		close(c.awaited)
		c.awaited = nil
	}
}
