package run

import (
	"encoding/json/jsontext"
	"errors"

	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// Quota is an upper bound. The zero value is unlimited, and NewQuota(0) allows
// nothing. In JSON, {"maximum":null} is unlimited and {"maximum":0} allows
// nothing.
type Quota struct {
	maximum uint64
	limited bool
}

func NewQuota(maximum uint64) Quota { return Quota{maximum: maximum, limited: true} }

// Maximum returns the bound, or false if q is unlimited.
func (q Quota) Maximum() (uint64, bool) { return q.maximum, q.limited }

// Allows reports whether the sum of quantities is within the bound. The sum
// does not overflow.
func (q Quota) Allows(quantities ...uint64) bool {
	return !q.limited || sumFits(q.maximum, quantities...)
}

func (q Quota) allocate(granted uint64, child Quota) (uint64, bool) {
	if !q.limited {
		return 0, true
	}
	if !child.limited || !q.Allows(granted, child.maximum) {
		return 0, false
	}
	return granted + child.maximum, true
}

func (q Quota) MarshalJSONTo(encoder *jsontext.Encoder) error {
	wire := quotaWire[*uint64]{}
	if q.limited {
		wire.Maximum = new(q.maximum)
	}
	return jsoncodec.Encode(encoder, &wire)
}

func (q *Quota) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	wire, err := jsoncodec.Decode[quotaWire[jsontext.Value]](decoder)
	if err != nil {
		return err
	}
	if len(wire.Maximum) == 0 {
		return errors.New("run: quota maximum is required")
	}
	if wire.Maximum.Kind() == jsontext.KindNull {
		*q = Quota{}
		return nil
	}
	maximum, err := jsoncodec.Unmarshal[uint64](wire.Maximum)
	if err != nil {
		return err
	}
	*q = NewQuota(maximum)
	return nil
}

func (Quota) JSONSchemaModel() any { return quotaWire[*uint64]{} }

type quotaWire[T any] struct {
	Maximum T `json:"maximum" jsonschema:"nullable"`
}
