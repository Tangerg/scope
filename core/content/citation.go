package content

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/jsonschema"
)

var ErrInvalidCitation = errors.New("content: invalid citation")

type CitationSourceKind string

const (
	CitationSourceURI       CitationSourceKind = "uri"
	CitationSourceReference CitationSourceKind = "reference"
)

var citationSourceKinds = CitationSource{}.JSONSchemaConstraints().Union

func (CitationSourceKind) JSONSchemaEnum() []string { return citationSourceKinds.Values() }

func (c CitationSourceKind) Valid() bool { return slices.Contains(c.JSONSchemaEnum(), string(c)) }

// CitationSource identifies the cited material. A URI may use any scheme,
// including file and urn, may have a fragment, and satisfies
// [jsonschema.ResourceURIFormat]. Validate does not resolve it.
type CitationSource struct {
	Kind  CitationSourceKind `json:"kind"`
	Value string             `json:"value" jsonschema:"minLength=1"`
}

func (CitationSource) JSONSchemaConstraints() jsonschema.Constraints {
	return jsonschema.Constraints{Union: &jsonschema.TaggedUnion{Discriminator: "kind", Variants: []jsonschema.Variant{
		{
			Value: string(CitationSourceURI), Required: []string{"value"},
			Properties: map[string]jsonschema.Constraints{"value": {Format: jsonschema.ResourceURIFormat}},
		},
		{Value: string(CitationSourceReference), Required: []string{"value"}},
	}}}
}

func (c CitationSource) Validate() error {
	if !utf8.ValidString(c.Value) {
		return fmt.Errorf("%w: source value must be valid UTF-8", ErrInvalidCitation)
	}
	if !c.Kind.Valid() {
		return fmt.Errorf("%w: unknown source kind %q", ErrInvalidCitation, c.Kind)
	}
	if strings.TrimSpace(c.Value) == "" || strings.TrimSpace(c.Value) != c.Value {
		return fmt.Errorf("%w: source value must be non-empty without surrounding whitespace", ErrInvalidCitation)
	}
	if c.Kind == CitationSourceURI && !jsonschema.ValidResourceURI(c.Value) {
		return fmt.Errorf("%w: source URI %q must be a valid resource URI", ErrInvalidCitation, c.Value)
	}
	return nil
}

// Citation names the source behind a text part and the passage quoted from it.
// The provider's own page or character coordinates stay in the response
// metadata.
type Citation struct {
	Source CitationSource `json:"source"`
	Title  string         `json:"title,omitempty"`
	Quote  string         `json:"quote,omitempty"`
}

func (c Citation) Validate() error {
	if err := c.Source.Validate(); err != nil {
		return err
	}
	if !utf8.ValidString(c.Title) || !utf8.ValidString(c.Quote) {
		return fmt.Errorf("%w: title and quote must be valid UTF-8", ErrInvalidCitation)
	}
	if strings.TrimSpace(c.Title) != c.Title {
		return fmt.Errorf("%w: title must not have surrounding whitespace", ErrInvalidCitation)
	}
	return nil
}
