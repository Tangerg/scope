package content

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/internal/wirejson"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/jsonschema"
)

var ErrInvalidBlock = errors.New("content: invalid block")

type Kind string

const (
	Text  Kind = "text"
	Media Kind = "media"
)

var blockKinds = Block{}.JSONSchemaConstraints().Union

func (Kind) JSONSchemaEnum() []string { return blockKinds.Values() }

// Block carries content, never a control instruction, tool call, or nested result.
type Block struct {
	Kind      Kind         `json:"kind"`
	Text      string       `json:"text,omitempty" jsonschema:"minLength=1"`
	Media     *media.Media `json:"media,omitzero"`
	Citations []Citation   `json:"citations,omitempty"`
	Metadata  metadata.Map `json:"metadata,omitzero"`
}

func (Block) JSONSchemaConstraints() jsonschema.Constraints {
	return jsonschema.Constraints{Union: &jsonschema.TaggedUnion{Discriminator: "kind", Variants: []jsonschema.Variant{
		{Value: string(Text), Required: []string{"text"}, Optional: []string{"citations"}},
		{Value: string(Media), Required: []string{"media"}},
	}}}
}

func (b Block) Validate() error {
	if err := b.Metadata.Validate(); err != nil {
		return fmt.Errorf("%w: metadata: %w", ErrInvalidBlock, err)
	}
	fields := make([]string, 0, 3)
	if b.Text != "" {
		fields = append(fields, "text")
	}
	if b.Media != nil {
		fields = append(fields, "media")
	}
	if len(b.Citations) > 0 {
		fields = append(fields, "citations")
	}

	if !blockKinds.Matches(string(b.Kind), fields...) {
		return fmt.Errorf("%w: payload does not match kind %q", ErrInvalidBlock, b.Kind)
	}
	if !utf8.ValidString(b.Text) {
		return fmt.Errorf("%w: text must be valid UTF-8", ErrInvalidBlock)
	}
	for i := range b.Citations {
		if err := b.Citations[i].Validate(); err != nil {
			return fmt.Errorf("%w: citations[%d]: %w", ErrInvalidBlock, i, err)
		}
	}
	if b.Media != nil {
		if err := b.Media.Validate(); err != nil {
			return fmt.Errorf("%w: media: %w", ErrInvalidBlock, err)
		}
	}
	return nil
}

func (b Block) Clone() Block {
	b.Media = b.Media.Clone()
	b.Citations = slices.Clone(b.Citations)
	b.Metadata = b.Metadata.Clone()
	return b
}

func (b Block) MarshalJSON() ([]byte, error) {
	if err := b.Validate(); err != nil {
		return nil, err
	}
	return jsonv2.Marshal(wireBlock(b), jsonv2.Deterministic(true))
}

func (b *Block) UnmarshalJSON(data []byte) error {
	return wirejson.Decode(data, (*wireBlock)(b), ErrInvalidBlock, "content", func(value *wireBlock) error {
		return (*Block)(value).Validate()
	})
}

type wireBlock Block

func (Block) JSONSchemaModel() any { return wireBlock{} }
