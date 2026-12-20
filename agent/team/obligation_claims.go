package team

import (
	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
)

type obligationClaims struct {
	parent run.ProcessID
	step   uint64
	first  int
}

func (o *obligationClaims) claimParent(parent run.ProcessID) bool {
	if o.parent.Valid() && o.parent != parent {
		return false
	}
	o.parent = parent
	return true
}

// Tasks form an append-only history. A decision declares its new tasks
// followed by its controls, so every surviving request must identify the
// same first position. Distinct slots then cannot share a request.
func (o *obligationClaims) claimEffect(effect run.EffectID, position int) bool {
	if uint64(effect.Index) > uint64(position) || !o.claimParent(effect.Process) {
		return false
	}
	first := position - int(effect.Index)
	if o.step == 0 {
		o.step, o.first = effect.Step, first
	}
	return o.step == effect.Step && o.first == first
}

func (o *obligationClaims) claimInvocation(invocation child.Invocation, position int) bool {
	if request := invocation.Request(); request.Valid() {
		return o.claimEffect(request, position)
	}
	if process := invocation.Process(); process.Valid() {
		parent, _ := process.Parent()
		return o.claimParent(parent)
	}
	return true
}
