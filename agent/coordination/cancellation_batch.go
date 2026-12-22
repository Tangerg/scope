package coordination

import (
	"fmt"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
)

// A winner declares only cancellations, all in one Step. The kernel retains
// their identities even after the targets exit. Rebuild this delivery index
// from those identities instead of checkpointing another list of receipts.
type cancellationBatch struct {
	process run.ProcessID
	step    uint64
	pending []bool
}

func (c *cancellationBatch) restore(point run.RestorePoint, calls []child.Invocation, winner uint32) error {
	for id := range point.Effects {
		if c.pending == nil {
			if id.Step <= 1 {
				return ErrInvalidExecutionState
			}
			// A gap also needed a distinct admitted loser. Rejected starts
			// never had a process that could be canceled.
			eligible := 0
			for index, call := range calls {
				if uint32(index) != winner && !call.Rejection().Valid() {
					eligible++
				}
			}
			c.process, c.step = id.Process, id.Step
			c.pending = make([]bool, eligible)
		}
		if id.Step != c.step || uint64(id.Index) >= uint64(len(c.pending)) {
			return ErrInvalidExecutionState
		}
		c.pending[id.Index] = true
	}
	c.trim()
	return nil
}

func (c *cancellationBatch) accept(completion run.Completion) error {
	id := completion.Effect
	if id.Process != c.process || id.Step != c.step || uint64(id.Index) >= uint64(len(c.pending)) || !c.pending[id.Index] {
		return ErrInvalidProtocol
	}
	if completion.Outcome.Status() != run.SettlementStatusSucceeded {
		return fmt.Errorf("%w: competition cancellation failed", ErrInvalidProtocol)
	}
	c.pending[id.Index] = false
	c.trim()
	return nil
}

// Only the settled suffix can be released without moving receipt slots.
func (c *cancellationBatch) trim() {
	for len(c.pending) > 0 && !c.pending[len(c.pending)-1] {
		c.pending = c.pending[:len(c.pending)-1]
	}
}
