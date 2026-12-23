package planning

import (
	"encoding/json/jsontext"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// Plan is an immutable sequence of Action names. The empty Plan is valid: it is
// the answer for a Goal that is already satisfied.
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

func (p Plan) Actions() []string { return slices.Clone(p.actions) }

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
