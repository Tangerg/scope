package run

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

var ErrInvalidCapability = errors.New("run: invalid capability")

// ErrCapabilityDenied reports authority a Process was not granted: an Effect
// that requires it, or a child start that would pass it on.
var ErrCapabilityDenied = NewClassifiedError(FailureKindContract, "runtime.capability.denied", "run: capability denied")

// Capability is one stable qualified authority name understood by a
// Program's dispatcher or another external boundary. The Framework only
// enforces possession and attenuation; it does not assign product meaning.
type Capability struct{ name string }

func ParseCapability(name string) (Capability, error) {
	if !QualifiedName(name).Valid() {
		return Capability{}, ErrInvalidCapability
	}
	return Capability{name: name}, nil
}

func (c Capability) String() string { return c.name }

func (c Capability) compare(other Capability) int { return strings.Compare(c.name, other.name) }

func (c Capability) Valid() bool { return c.name != "" }

func (c Capability) MarshalText() ([]byte, error) {
	if !c.Valid() {
		return nil, ErrInvalidCapability
	}
	return []byte(c.name), nil
}

func (Capability) JSONSchemaModel() any { return "" }

func (c *Capability) UnmarshalText(text []byte) error {
	value, err := ParseCapability(string(text))
	if err != nil {
		return err
	}
	*c = value
	return nil
}

// CapabilitySet is an immutable, sorted set of authority names. Its zero value
// is the valid empty set, encoded as an empty JSON array. JSON null is invalid.
type CapabilitySet struct{ values []Capability }

func NewCapabilitySet(capabilities ...Capability) (CapabilitySet, error) {
	values := slices.Clone(capabilities)
	for _, capability := range values {
		if !capability.Valid() {
			return CapabilitySet{}, ErrInvalidCapability
		}
	}
	slices.SortFunc(values, Capability.compare)
	values = slices.Compact(values)
	return CapabilitySet{values: values}, nil
}

// Values returns an independently owned, sorted capability slice.
func (c CapabilitySet) Values() []Capability { return slices.Clone(c.values) }

func (c CapabilitySet) Contains(capability Capability) bool {
	if !capability.Valid() {
		return false
	}
	_, found := slices.BinarySearchFunc(c.values, capability, Capability.compare)
	return found
}

// Equal reports whether both sets grant exactly the same capabilities.
func (c CapabilitySet) Equal(other CapabilitySet) bool { return slices.Equal(c.values, other.values) }

func (c CapabilitySet) Allows(requested CapabilitySet) bool { return c.admit(requested) == nil }

func (c CapabilitySet) admit(requested CapabilitySet) error {
	for _, capability := range requested.values {
		if !c.Contains(capability) {
			return fmt.Errorf("%w: %s", ErrCapabilityDenied, capability)
		}
	}
	return nil
}

// Construction and decode already guarantee valid, sorted, unique grants, and a
// nil slice encodes as the empty-set array the contract requires.
func (c *CapabilitySet) MarshalJSONTo(encoder *jsontext.Encoder) error {
	return jsoncodec.Encode(encoder, &c.values)
}

func (CapabilitySet) JSONSchemaModel() any { return []Capability{} }

// UnmarshalJSONFrom rejects duplicate grants and null; ordering is normalized.
// Construction accepts duplicates because its arguments describe a set.
func (c *CapabilitySet) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	values, err := jsoncodec.Decode[[]Capability](decoder)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidCapability, err)
	}
	if values == nil {
		return ErrInvalidCapability
	}
	value, err := NewCapabilitySet(values...)
	if err != nil || len(value.values) != len(values) {
		return ErrInvalidCapability
	}
	*c = value
	return nil
}
