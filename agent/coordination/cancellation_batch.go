package coordination

import (
	"fmt"

	"github.com/Tangerg/scope/agent/run"
)

// The winning Step issues only cancellations. Their Effects own the targets.
// An index is still pending until its receipt arrives, regardless of when the
// target exits. Only the settled suffix can be dropped without moving slots.
type cancellationBatch struct {
	Process run.ProcessID `json:"process"`
	Step    uint64        `json:"step"`
	Pending []bool        `json:"pending"`
}

func (c *cancellationBatch) accept(completion run.Completion) error {
	id := completion.Effect
	if c == nil || id.Process != c.Process || id.Step != c.Step || uint64(id.Index) >= uint64(len(c.Pending)) || !c.Pending[id.Index] {
		return ErrInvalidProtocol
	}
	if completion.Outcome.Status() != run.SettlementStatusSucceeded {
		return fmt.Errorf("%w: competition cancellation failed", ErrInvalidProtocol)
	}
	c.Pending[id.Index] = false
	for len(c.Pending) > 0 && !c.Pending[len(c.Pending)-1] {
		c.Pending = c.Pending[:len(c.Pending)-1]
	}
	return nil
}

func (c *cancellationBatch) valid(parent run.ProcessID, calls []candidateCall, winner uint32) bool {
	if !c.Process.Valid() || parent.Valid() && c.Process != parent || c.Step == 0 || len(c.Pending) == 0 || !c.Pending[len(c.Pending)-1] {
		return false
	}
	// A settled gap also needed a distinct admitted loser. A rejected
	// start never had a process that could be canceled.
	eligible := 0
	for index, call := range calls {
		if uint32(index) != winner && !call.Invocation.Rejection().Valid() {
			eligible++
		}
	}
	return len(c.Pending) <= eligible
}
