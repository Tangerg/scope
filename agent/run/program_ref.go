package run

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

var ErrInvalidProgramRef = errors.New("run: invalid program reference")

type Compiler struct{ build string }

// ProgramRef identifies a frozen declaration across executions and recovery.
// Its digest is derived from the same declaration written to the log.
type ProgramRef struct {
	declaration programIdentityWire
	digest      Digest
}

func newProgramRef(wire programIdentityWire) (ProgramRef, error) {
	if !QualifiedName(wire.Name).Valid() || !ValidDescription(wire.Build) ||
		wire.Revision != "" && !ValidDescription(wire.Revision) ||
		!wire.Contract.Valid() || !wire.Configuration.Valid() || !wire.Children.Valid() {
		return ProgramRef{}, ErrInvalidProgramRef
	}
	digest, err := digestJSON(wire)
	if err != nil {
		return ProgramRef{}, err
	}
	return ProgramRef{declaration: wire, digest: digest}, nil
}

func (p ProgramRef) Name() string   { return p.declaration.Name }
func (p ProgramRef) Build() string  { return p.declaration.Build }
func (p ProgramRef) Digest() Digest { return p.digest }
func (p ProgramRef) Valid() bool    { return p.digest.Valid() }

// A log can admit Effects from the declaration alone, even without the
// implementation that will dispatch them during execution.
func (p ProgramRef) admitEffect(effect Effect, granted CapabilitySet) error {
	if !granted.Allows(effect.Policy().RequiredCapabilities) {
		return ErrInvalidCapability
	}
	if !p.declaration.Dispatch && effect.Target() == EffectTargetDispatcher {
		return fmt.Errorf("%w: the Program has no Dispatcher", ErrInvalidEffect)
	}
	return nil
}

func (p ProgramRef) String() string {
	if !p.Valid() {
		return "<invalid-program-ref>"
	}
	return p.Name() + "+" + p.digest.String()
}

func (p *ProgramRef) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if !p.Valid() {
		return ErrInvalidProgramRef
	}
	return jsoncodec.Encode(encoder, &p.declaration)
}

func (p *ProgramRef) UnmarshalJSON(data []byte) error {
	wire, err := jsonwire.Decode[programIdentityWire](data)
	if err != nil {
		return err
	}
	value, err := newProgramRef(wire)
	if err == nil {
		*p = value
	}
	return err
}

func (ProgramRef) JSONSchemaModel() any { return programIdentityWire{} }

type programIdentityWire struct {
	Name          string `json:"name"`
	Build         string `json:"build"`
	Contract      Digest `json:"contract"`
	Configuration Digest `json:"configuration"`
	Revision      string `json:"revision" jsonwire:"required"`
	Children      Digest `json:"children"`
	Dispatch      bool   `json:"dispatch" jsonwire:"required"`
}
