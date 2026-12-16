package jsonschema

import (
	"fmt"
	"slices"

	reflection "github.com/invopop/jsonschema"
)

// TaggedUnion selects the payload fields of an object by a string property.
// Properties outside all variants are common to every case. Several variants
// can share a value when more than one payload shape is valid.
type TaggedUnion struct {
	Discriminator string
	Variants      []Variant
}

// Variant identifies the fields a discriminator value requires or permits.
type Variant struct {
	Value    string
	Required []string
	Optional []string
	// Properties refines the allowed payload fields only in this branch.
	Properties map[string]Constraints
}

// Values returns the discriminator vocabulary in declaration order.
func (t TaggedUnion) Values() []string {
	var values []string
	for _, v := range t.Variants {
		if !slices.Contains(values, v.Value) {
			values = append(values, v.Value)
		}
	}
	return values
}

// Matches checks presence only. Supply the names of populated payload fields,
// excluding the discriminator and common fields.
func (t TaggedUnion) Matches(value string, fields ...string) bool {
	for _, v := range t.Variants {
		if v.Value == value && v.matches(fields) {
			return true
		}
	}
	return false
}

func (v Variant) matches(fields []string) bool {
	for _, name := range v.Required {
		if !slices.Contains(fields, name) {
			return false
		}
	}
	for _, name := range fields {
		if !v.allows(name) {
			return false
		}
	}
	return true
}

func (v Variant) allows(name string) bool {
	return slices.Contains(v.Required, name) || slices.Contains(v.Optional, name)
}

func (t TaggedUnion) schema(shape *reflection.Schema, definitions reflection.Definitions) ([]*reflection.Schema, error) {
	if shape == nil || shape.Properties == nil || len(t.Variants) == 0 {
		return nil, fmt.Errorf("tagged union requires an object with variants")
	}
	tag, ok := shape.Properties.Get(t.Discriminator)
	if !ok {
		return nil, fmt.Errorf("unknown discriminator %q", t.Discriminator)
	}
	tag, err := referencedShape(tag, definitions)
	if err != nil {
		return nil, err
	}
	if tag == nil || tag.Type != schemaTypeString {
		return nil, fmt.Errorf("discriminator %q must be a string", t.Discriminator)
	}
	var payload []string
	for _, v := range t.Variants {
		for _, name := range slices.Concat(v.Required, v.Optional) {
			if _, exists := shape.Properties.Get(name); !exists || name == t.Discriminator {
				return nil, fmt.Errorf("invalid payload property %q for variant %q", name, v.Value)
			}
			if !slices.Contains(payload, name) {
				payload = append(payload, name)
			}
		}
	}
	alternatives := make([]*reflection.Schema, 0, len(t.Variants))
	for _, v := range t.Variants {
		branch := &reflection.Schema{
			Properties: reflection.NewProperties(),
			Required:   append([]string{t.Discriminator}, v.Required...),
		}
		branch.Properties.Set(t.Discriminator, &reflection.Schema{Const: v.Value})
		for _, name := range payload {
			if !v.allows(name) {
				branch.Properties.Set(name, reflection.FalseSchema)
			}
		}
		for name, constraint := range v.Properties {
			if !v.allows(name) {
				return nil, fmt.Errorf("constraint on undeclared payload %q for variant %q", name, v.Value)
			}
			field, _ := shape.Properties.Get(name)
			projected, err := constraint.schema(field, definitions)
			if err != nil {
				return nil, err
			}
			branch.Properties.Set(name, projected)
		}
		alternatives = append(alternatives, branch)
	}
	return alternatives, nil
}
