package planning

import (
	"encoding/json/jsontext"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// Plan is an immutable ordered Action sequence. Cost belongs to the Actions
// evaluated by Problem, never to the Planner's answer.
// An empty Plan is valid and represents an already-satisfied
// Goal; Planner's separate found result distinguishes it from no solution.
type Plan struct {
	actions []string
}

func NewPlan(actions ...string) (Plan, error) {
	for index, name := range actions {
		if !run.QualifiedName(name).Valid() {
			return Plan{}, fmt.Errorf("%w: invalid Action name %q at step %d", ErrInvalidPlan, name, index)
		}
	}
	return Plan{actions: slices.Clone(actions)}, nil
}

// Actions returns an independently owned slice of Action names in execution order.
func (p Plan) Actions() []string { return slices.Clone(p.actions) }

// jsonv2 encodes a nil slice as [], so the "actions":[] empty-set shape needs no
// defensive copy or nil normalization here.
func (p *Plan) MarshalJSONTo(encoder *jsontext.Encoder) error {
	return jsoncodec.Encode(encoder, &planWire{Actions: p.actions})
}

func (p *Plan) UnmarshalJSON(data []byte) error {
	wire, err := jsonwire.Decode[planWire](data)
	if err != nil {
		return fmt.Errorf("%w: decode: %w", ErrInvalidPlan, err)
	}
	value, err := NewPlan(wire.Actions...)
	if err != nil {
		return err
	}
	*p = value
	return nil
}

type planWire struct {
	Actions []string `json:"actions" jsonwire:"required"`
}
