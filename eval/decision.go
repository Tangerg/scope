package eval

import (
	"encoding/json/jsontext"
	"fmt"

	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// Policy names the rule behind a [Decision].
type Policy struct {
	Namespace string `json:"namespace,omitzero"`
	Name      string `json:"name"`
}

func (p Policy) String() string {
	return qualifiedName(p.Namespace, p.Name)
}

func (p Policy) Validate() error {
	if err := validateMetricPart("policy namespace", p.Namespace, true); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidReport, err)
	}
	if err := validateMetricPart("policy name", p.Name, false); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidReport, err)
	}
	return nil
}

// Decision is a verdict with the rule that led to it, which Policy and
// Parameters identify.
type Decision struct {
	Policy     Policy       `json:"policy"`
	Parameters metadata.Map `json:"parameters,omitzero"`
	Verdict    Verdict      `json:"verdict"`
}

func (d Decision) Validate() error {
	if err := d.Policy.Validate(); err != nil {
		return err
	}
	if !d.Verdict.Decided() {
		return fmt.Errorf("%w: decision verdict must be pass or fail", ErrInvalidReport)
	}
	return nil
}

func (d Decision) clone() Decision {
	d.Parameters = d.Parameters.Clone()
	return d
}

func (d *Decision) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := d.Validate(); err != nil {
		return err
	}
	return jsoncodec.Encode(encoder, (*wireDecision)(d))
}

func (d *Decision) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return jsoncodec.Admit(decoder, (*wireDecision)(d), ErrInvalidReport, "decision", func(candidate *wireDecision) error {
		return (*Decision)(candidate).Validate()
	})
}

type wireDecision Decision
