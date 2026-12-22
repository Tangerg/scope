package run

type readyQueue struct {
	head        *processState
	tail        *processState
	lastSkipped *processState
}

func (r *readyQueue) empty() bool { return r.head == nil }

func (r *readyQueue) holds(p *processState) bool { return p.nextReady != nil || r.tail == p }

func (r *readyQueue) push(p *processState) {
	if r.holds(p) {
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
	r.lastSkipped = nil
	return r.unlink(nil, r.head)
}

func (r *readyQueue) popTerminal() *processState {
	previous, p := r.lastSkipped, r.head
	if previous != nil {
		p = previous.nextReady
	}
	for p != nil && !p.terminal.Valid() {
		previous, p = p, p.nextReady
	}
	r.lastSkipped = previous
	return r.unlink(previous, p)
}

func (r *readyQueue) reconsider() { r.lastSkipped = nil }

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
