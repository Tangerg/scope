package planning

import (
	"encoding/json/jsontext"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// Plan is an immutable ordered Action sequence. Its cost belongs to the Actions
// a Problem evaluates, never to the Planner's answer. An empty Plan is valid and
// answers an already satisfied Goal; the Planner's separate found result
// distinguishes it from no solution.
type Plan struct {
	actions []string
}

func NewPlan(actions ...string) (Plan, error) {
	return planFromOwned(slices.Clone(actions))
}

func planFromOwned(actions []string) (Plan, error) {
	for index, name := range actions {
		if !run.QualifiedName(name).Valid() {
			return Plan{}, fmt.Errorf("%w: invalid Action name %q at step %d", ErrInvalidPlan, name, index)
		}
	}
	return Plan{actions: actions}, nil
}

// Actions returns an independently owned slice of Action names in execution order.
func (p Plan) Actions() []string { return slices.Clone(p.actions) }

// jsonv2 encodes a nil slice as [], so the "actions":[] empty-set shape needs no
// defensive copy or nil normalization here.
func (p *Plan) MarshalJSONTo(encoder *jsontext.Encoder) error {
	return jsoncodec.Encode(encoder, &planWire{Actions: p.actions})
}

func (p *Plan) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	wire, err := jsoncodec.Decode[planWire](decoder)
	if err != nil {
		return fmt.Errorf("%w: decode: %w", ErrInvalidPlan, err)
	}
	if wire.Actions == nil {
		return fmt.Errorf("%w: actions array is required", ErrInvalidPlan)
	}
	value, err := planFromOwned(wire.Actions)
	if err != nil {
		return err
	}
	*p = value
	return nil
}

type planWire struct {
	Actions []string `json:"actions"`
}
