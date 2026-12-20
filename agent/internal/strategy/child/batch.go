package child

import (
	"context"
	"errors"

	"github.com/Tangerg/scope/agent/run"
)

// Cursor belongs to one fixed batch. It can restart at zero after restore
// because it only skips irreversible transitions in the owning slots.
type Cursor struct {
	firstRequest int
	firstOpen    int
	running      map[run.ProcessID]int
}

// Batch addresses the owning strategy's slots without retaining a second
// slice or a closure over a former window.
type Batch struct {
	cursor *Cursor
	size   int
	at     func(position int) *Invocation
}

func (c *Cursor) Batch(size int, at func(position int) *Invocation) Batch {
	return Batch{cursor: c, size: size, at: at}
}

func (b Batch) Admitted() bool {
	for b.cursor.firstRequest < b.size && !b.at(b.cursor.firstRequest).Request().Valid() {
		b.cursor.firstRequest++
	}
	return b.cursor.firstRequest == b.size
}

func (b Batch) Drained() bool {
	for b.cursor.firstOpen < b.size && b.at(b.cursor.firstOpen).Done() {
		b.cursor.firstOpen++
	}
	return b.cursor.firstOpen == b.size
}

// Accept returns the matching position, or -1 for an unrelated message.
// A completion names its slot, but only the full request ID can settle it.
// Exits name a running Process and carry no declaration index.
func (b Batch) Accept(message run.Message) (int, error) {
	switch value := message.(type) {
	case run.Completion:
		if uint64(value.Effect.Index) >= uint64(b.size) {
			return -1, nil
		}
		position := int(value.Effect.Index)
		invocation := b.at(position)
		if accepted, err := invocation.Accept(message); !accepted {
			return -1, err
		}
		if b.cursor.running != nil {
			if process := invocation.Process(); process.Valid() {
				b.cursor.running[process] = position
			}
		}
		return position, nil
	case run.Exit:
		return b.acceptExit(&value), nil
	}
	return -1, nil
}

func (b Batch) acceptExit(exit *run.Exit) int {
	if b.Drained() {
		return -1
	}
	if b.cursor.running == nil {
		first := b.cursor.firstOpen
		if b.at(first).acceptExit(exit) {
			return first
		}
		// For a short suffix scanning is cheaper than allocating an
		// index, including when every exit arrives in reverse order.
		const scanLimit = 32
		if b.size-first <= scanLimit {
			for i := first + 1; i < b.size; i++ {
				if b.at(i).acceptExit(exit) {
					return i
				}
			}
			return -1
		}
		b.cursor.running = make(map[run.ProcessID]int, b.size-first)
		for position := first; position < b.size; position++ {
			if process := b.at(position).Process(); process.Valid() {
				b.cursor.running[process] = position
			}
		}
	}
	if position, ok := b.cursor.running[exit.Child]; ok && b.at(position).acceptExit(exit) {
		delete(b.cursor.running, exit.Child)
		return position
	}
	return -1
}

// Parent checks the batch as one declaration: each unanswered child start sits at its
// own Effect index within one Step, each started child carries the key
// expected at its position, and all share one parent. It returns that parent,
// or zero when no invocation has reached the Runtime yet.
func (b Batch) Parent(ctx context.Context, expectedKey func(position int) (run.ChildKey, error)) (run.ProcessID, error) {
	var parent run.ProcessID
	var step uint64
	for position := range b.size {
		if err := ctx.Err(); err != nil {
			return run.ProcessID{}, err
		}
		current, declared, err := b.at(position).declaration(position, expectedKey)
		if err != nil {
			return run.ProcessID{}, err
		}
		if current.Valid() {
			if parent.Valid() && parent != current {
				return run.ProcessID{}, errInvalidBatch
			}
			parent = current
		}
		if declared != 0 {
			if step != 0 && step != declared {
				return run.ProcessID{}, errInvalidBatch
			}
			step = declared
		}
	}
	return parent, nil
}

var errInvalidBatch = errors.New("child: invocations do not form one declared batch")
