package run

import "sync"

// commitSignal wakes every reader waiting for a writer's next commit. They share
// one channel that the first of them creates, so a commit nobody awaits
// allocates nothing. Its zero value is ready to use.
type commitSignal struct {
	mu     sync.Mutex
	next   chan struct{}
	closed bool
}

// wait returns a channel closed by the next notify. After close it returns nil,
// which never becomes ready, because nothing else will commit.
func (c *commitSignal) wait() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.next == nil && !c.closed {
		c.next = make(chan struct{})
	}
	return c.next
}

func (c *commitSignal) notify() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.wake()
}

// close wakes the last readers. No reader can start waiting behind it, since
// both take the same lock.
func (c *commitSignal) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	c.wake()
}

func (c *commitSignal) wake() {
	if c.next != nil {
		close(c.next)
		c.next = nil
	}
}
