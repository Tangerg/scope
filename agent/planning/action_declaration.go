package planning

import (
	"encoding/json/jsontext"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// actionDeclaration carries only the facts needed to plan and declare Effects;
// executable capabilities never enter the definition's action manifest.
type actionDeclaration struct {
	action     Action
	policy     run.EffectPolicy
	child      run.ChildBinding
	childInput ChildInputFunc
}

func (a actionDeclaration) delegatesToChild() bool { return a.child.Valid() }

func (a actionDeclaration) valid() bool {
	if !a.action.Valid() {
		return false
	}
	if a.delegatesToChild() {
		return !a.policy.Valid()
	}
	return a.childInput == nil && a.policy.Valid()
}

// MarshalJSONTo defines the declarative part of the Action's program identity.
// Revision identifies the cost and child input callbacks.
func (a *actionDeclaration) MarshalJSONTo(encoder *jsontext.Encoder) error {
	type identity struct {
		Name, Description      string
		Preconditions, Effects []Condition
		Policy                 run.EffectPolicy
		Child                  *run.ProgramRef `json:"child,omitzero"`
		Budget                 run.Budget
		Capabilities           run.CapabilitySet
	}
	var child *run.ProgramRef
	if a.delegatesToChild() {
		child = new(a.child.Program.ProgramRef())
	}
	return jsoncodec.Encode(encoder, &identity{
		Name: a.action.Name(), Description: a.action.Description(),
		Preconditions: a.action.Preconditions(), Effects: a.action.Effects(),
		Policy: a.policy, Child: child, Budget: a.child.Budget, Capabilities: a.child.Capabilities,
	})
}
