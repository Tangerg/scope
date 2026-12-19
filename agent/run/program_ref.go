package run

import (
	jsonv2 "encoding/json/v2"
	"errors"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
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

func (p ProgramRef) String() string {
	if !p.Valid() {
		return "<invalid-program-ref>"
	}
	return p.Name() + "+" + p.digest.String()
}

func (p ProgramRef) MarshalJSON() ([]byte, error) {
	if !p.Valid() {
		return nil, ErrInvalidProgramRef
	}
	return jsonv2.Marshal(p.declaration)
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
}
