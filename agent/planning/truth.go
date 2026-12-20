package planning

import (
	"encoding/json/jsontext"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/internal/enum"
)

// Truth is the three-valued truth of one observed condition. TruthUnknown is
// not a synonym for TruthFalse: it means the current WorldState does not establish either
// known value. The zero value is invalid; callers must choose explicitly.
type Truth string

const (
	TruthUnknown Truth = "unknown"
	TruthFalse   Truth = "false"
	TruthTrue    Truth = "true"
)

func (t Truth) Valid() bool { return t == TruthUnknown || t.known() }

// TruthUnknown is absence, never a serialized value; known, JSONSchemaEnum, and the
// JSON codec all project wireTruths, so the wire tokens and schema cannot diverge.
var wireTruths = []Truth{TruthFalse, TruthTrue}

func (t Truth) known() bool { return slices.Contains(wireTruths, t) }

func (Truth) JSONSchemaEnum() []string { return enumNames(wireTruths) }

func (t Truth) String() string { return enum.String(t) }

func (t *Truth) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if !t.known() {
		return fmt.Errorf("%w: truth value %q", ErrInvalidCondition, t)
	}
	return encoder.WriteToken(jsontext.String(t.String()))
}

func (t *Truth) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	token, err := decoder.ReadToken()
	if err != nil {
		return fmt.Errorf("%w: decode Truth: %w", ErrInvalidCondition, err)
	}
	if token.Kind() != jsontext.KindString {
		return fmt.Errorf("%w: truth must be a string", ErrInvalidCondition)
	}
	decoded := Truth(token.String())
	if !decoded.known() {
		return fmt.Errorf("%w: unsupported truth %q", ErrInvalidCondition, decoded)
	}
	*t = decoded
	return nil
}
