package child

import (
	"context"
	"errors"

	"github.com/Tangerg/scope/agent/run"
)

// Cursor belongs to one fixed launch. The process and Step address the
// whole declaration. The two offsets only skip irreversible transitions
// and can restart at zero on restore.
type Cursor struct {
	process      run.ProcessID
	step         uint64
	firstRequest int
	firstOpen    int
	running      map[run.ProcessID]int
}

func NewCursor(turn run.Turn) Cursor { return Cursor{process: turn.Process, step: turn.Step} }

// Batch addresses the owning strategy's slots without retaining a second
// slice or a closure over a former window.
type Batch struct {
	cursor *Cursor
	size   int
	at     func(position int) *Invocation
	key    func(int) (run.ChildKey, error)
}

func (c *Cursor) Batch(size int, at func(position int) *Invocation, key func(int) (run.ChildKey, error)) Batch {
	return Batch{cursor: c, size: size, at: at, key: key}
}

func (b Batch) Admitted() bool {
	for b.cursor.firstRequest < b.size && !b.at(b.cursor.firstRequest).Starting() {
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
		if value.Effect.Process != b.cursor.process || value.Effect.Step != b.cursor.step || uint64(value.Effect.Index) >= uint64(b.size) {
			return -1, nil
		}
		position := int(value.Effect.Index)
		invocation := b.at(position)
		key, err := b.key(position)
		if err != nil {
			return -1, err
		}
		if accepted, err := invocation.Confirm(value, key); !accepted {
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

// Restore binds the outstanding starts of a fixed window to one launch.
// The kernel guarantees distinct positions, so membership and count suffice.
func (b Batch) Restore(ctx context.Context, point run.RestorePoint) (uint64, error) {
	var step uint64
	outstanding := 0
	for id := range point.Effects {
		if uint64(id.Index) >= uint64(b.size) || !b.at(int(id.Index)).Starting() || step != 0 && step != id.Step {
			return 0, errInvalidBatch
		}
		step = id.Step
		outstanding++
	}
	return step, b.bind(ctx, point.Process(), step, outstanding)
}

// RestoreAdmitted requires all starts to have settled. Any remaining
// Effects belong to the enclosing strategy.
func (b Batch) RestoreAdmitted(ctx context.Context, parent run.ProcessID) error {
	return b.bind(ctx, parent, 0, 0)
}

func (b Batch) bind(ctx context.Context, parent run.ProcessID, step uint64, outstanding int) error {
	for position := range b.size {
		if err := ctx.Err(); err != nil {
			return err
		}
		invocation := b.at(position)
		if invocation.Done() {
			continue
		}
		if invocation.Starting() {
			outstanding--
			continue
		}
		key, err := b.key(position)
		if err != nil {
			return err
		}
		if err = invocation.BindRunning(parent, key); err != nil {
			return err
		}
	}
	if outstanding != 0 {
		return errInvalidBatch
	}
	*b.cursor = Cursor{process: parent, step: step}
	return nil
}

var errInvalidBatch = errors.New("child: invocations do not form one declared batch")
