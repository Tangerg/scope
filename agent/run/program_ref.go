package run

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

var ErrInvalidProgramRef = errors.New("run: invalid program reference")

// ProgramRef identifies a frozen declaration across executions and recovery.
// Its digest is derived from the same declaration written to the log.
type ProgramRef struct {
	declaration programDeclaration
	digest      Digest
}

func newProgramRef(declaration programDeclaration) (ProgramRef, error) {
	if declaration.Revision != "" && !ValidDescription(declaration.Revision) {
		return ProgramRef{}, fmt.Errorf("%w: a revision must be trimmed UTF-8 and at most %d bytes", ErrInvalidProgramRef, MaxDescriptionBytes)
	}
	if !QualifiedName(declaration.Name).Valid() || !declaration.Build.Valid() || !declaration.Contract.Valid() || !declaration.Configuration.Valid() || !declaration.Children.Valid() {
		return ProgramRef{}, ErrInvalidProgramRef
	}
	digest, err := digestJSON(declaration)
	if err != nil {
		return ProgramRef{}, err
	}
	return ProgramRef{declaration: declaration, digest: digest}, nil
}

func (p ProgramRef) Name() string   { return p.declaration.Name }
func (p ProgramRef) Build() Build   { return p.declaration.Build }
func (p ProgramRef) Digest() Digest { return p.digest }
func (p ProgramRef) Valid() bool    { return p.digest.Valid() }

// A log can admit Effects from the declaration alone, even without the
// implementation that will dispatch them during execution.
func (p ProgramRef) admitEffect(effect Effect, granted CapabilitySet) error {
	if err := granted.admit(effect.Policy().RequiredCapabilities); err != nil {
		return err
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
	declaration, err := jsonwire.Decode[programDeclaration](data)
	if err != nil {
		return err
	}
	value, err := newProgramRef(declaration)
	if err == nil {
		*p = value
	}
	return err
}

func (ProgramRef) JSONSchemaModel() any { return programDeclaration{} }

type programDeclaration struct {
	Name          string `json:"name"`
	Build         Build  `json:"build"`
	Contract      Digest `json:"contract"`
	Configuration Digest `json:"configuration"`
	Revision      string `json:"revision" jsonwire:"required"`
	Children      Digest `json:"children"`
	Dispatch      bool   `json:"dispatch" jsonwire:"required"`
}
