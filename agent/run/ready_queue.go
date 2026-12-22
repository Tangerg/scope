package run

// readyQueue holds the processes a tree can advance, in the order they became
// ready. It links them through processState, so queueing allocates nothing. A
// process may end while it is linked, and leaves the queue only through a pop.
type readyQueue struct {
	head *processState
	tail *processState
	// deferred ends the prefix popTerminal has already passed over.
	deferred *processState
}

func (r *readyQueue) empty() bool { return r.head == nil }

// push appends p unless it is already queued.
func (r *readyQueue) push(p *processState) {
	if p.nextReady != nil || r.tail == p {
		return
	}
	if r.tail == nil {
		r.head = p
	} else {
		r.tail.nextReady = p
	}
	r.tail = p
}

func (r *readyQueue) pop() *processState {
	r.deferred = nil
	return r.unlink(nil, r.head)
}

// popTerminal takes the first process that has only to exit and leaves the
// others in order. Repeated calls resume where the last one stopped, even when
// new work arrives behind it.
func (r *readyQueue) popTerminal() *processState {
	previous, p := r.deferred, r.head
	if previous != nil {
		p = previous.nextReady
	}
	for p != nil && !p.terminal.Valid() {
		previous, p = p, p.nextReady
	}
	r.deferred = previous
	return r.unlink(previous, p)
}

// reconsider lets popTerminal see the processes it passed over again, because
// one of them has since terminated.
func (r *readyQueue) reconsider() { r.deferred = nil }

func (r *readyQueue) unlink(previous, p *processState) *processState {
	if p == nil {
		return nil
	}
	if previous == nil {
		r.head = p.nextReady
	} else {
		previous.nextReady = p.nextReady
	}
	if r.tail == p {
		r.tail = previous
	}
	p.nextReady = nil
	return p
}
