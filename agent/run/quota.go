package run

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// Quota is an immutable optional upper bound. Its zero value is unlimited;
// NewQuota constructs a finite bound, including zero. A Quota is policy, never
// a usage counter or a reservation. Its JSON object preserves this distinction:
// {"maximum":null} is unlimited and {"maximum":0} permits no work.
type Quota struct {
	maximum uint64
	limited bool
}

func NewQuota(maximum uint64) Quota { return Quota{maximum: maximum, limited: true} }

// Maximum returns the finite upper bound, or false for an unlimited quota.
func (q Quota) Maximum() (uint64, bool) { return q.maximum, q.limited }

// Allows reports whether all quantities fit together, without unsigned overflow.
// Unlimited quotas impose no bound; callers still own counter and identity overflow.
func (q Quota) Allows(quantities ...uint64) bool {
	return !q.limited || resourceQuantitiesFit(q.maximum, quantities...)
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

func (q *Quota) MarshalJSONTo(encoder *jsontext.Encoder) error {
	wire := quotaWire{}
	if q.limited {
		wire.Maximum = new(q.maximum)
	}
	return jsoncodec.Encode(encoder, &wire)
}

func (q *Quota) UnmarshalJSON(data []byte) error {
	wire, err := jsonwire.Decode[struct {
		Maximum json.RawMessage `json:"maximum"`
	}](data)
	if err != nil {
		return err
	}
	if len(wire.Maximum) == 0 {
		return errors.New("run: quota maximum is required")
	}
	if bytes.Equal(bytes.TrimSpace(wire.Maximum), []byte(nullJSON)) {
		*q = Quota{}
		return nil
	}
	maximum, err := jsonwire.Decode[uint64](wire.Maximum)
	if err != nil {
		return err
	}
	*q = NewQuota(maximum)
	return nil
}

func (Quota) JSONSchemaModel() any { return quotaWire{} }

type quotaWire struct {
	Maximum *uint64 `json:"maximum" jsonschema:"nullable"`
}
