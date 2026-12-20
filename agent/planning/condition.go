package planning

import (
	"encoding/json/jsontext"
	"fmt"
	"slices"
	"strings"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// Condition is one immutable known truth requirement or prediction.
// TruthUnknown is represented by absence from a WorldState and therefore cannot be stored in a
// Condition.
type Condition struct {
	key   string
	truth Truth
}

func NewCondition(key string, truth Truth) (Condition, error) {
	condition := Condition{key: key, truth: truth}
	if !run.QualifiedName(key).Valid() || !truth.known() {
		return Condition{}, fmt.Errorf("%w: key %q and truth %s", ErrInvalidCondition, key, truth)
	}
	return condition, nil
}

func (c Condition) Key() string { return c.key }

func (c Condition) Truth() Truth { return c.truth }

func (c Condition) Valid() bool { return c.key != "" }

func (c *Condition) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if !c.Valid() {
		return ErrInvalidCondition
	}
	return jsoncodec.Encode(encoder, &conditionWire{Key: run.QualifiedName(c.key), Truth: c.truth})
}

func (c *Condition) UnmarshalJSON(data []byte) error {
	wire, err := jsonwire.Decode[conditionWire](data)
	if err != nil {
		return fmt.Errorf("%w: decode: %w", ErrInvalidCondition, err)
	}
	value, err := NewCondition(string(wire.Key), wire.Truth)
	if err != nil {
		return err
	}
	*c = value
	return nil
}

type conditionWire struct {
	Key   run.QualifiedName `json:"key"`
	Truth Truth             `json:"truth"`
}

func (Condition) JSONSchemaModel() any { return conditionWire{} }

// canonicalizeConditions owns the slice and can sort it in place.
func canonicalizeConditions(values []Condition) ([]Condition, error) {
	for index, condition := range values {
		if !condition.Valid() {
			return nil, fmt.Errorf("condition %d: %w", index, ErrInvalidCondition)
		}
	}
	slices.SortFunc(values, func(left, right Condition) int {
		return strings.Compare(left.key, right.key)
	})
	for index := 1; index < len(values); index++ {
		if values[index-1].key == values[index].key {
			return nil, fmt.Errorf("duplicate condition %q", values[index].key)
		}
	}
	return values, nil
}
