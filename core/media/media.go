package media

import (
	"encoding/base64"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/jsonschema"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

var (
	ErrNilMedia      = errors.New("media: nil media")
	ErrInvalidMIME   = errors.New("media: invalid MIME type")
	ErrInvalidSource = errors.New("media: invalid source")
)

type SourceKind string

const (
	SourceBytes     SourceKind = "bytes"
	SourceURI       SourceKind = "uri"
	SourceReference SourceKind = "reference"
)

var sourceKinds = Source{}.JSONSchemaConstraints().Union

func (SourceKind) JSONSchemaEnum() []string { return sourceKinds.Values() }

// Source is a tagged union: Kind selects the one field that is set. A URI
// satisfies [jsonschema.ResourceURIFormat].
type Source struct {
	Kind  SourceKind `json:"kind"`
	Bytes []byte     `json:"bytes,omitempty" jsonschema:"minLength=1"`
	URI   string     `json:"uri,omitempty" jsonschema:"minLength=1"`
	Ref   string     `json:"ref,omitempty" jsonschema:"minLength=1"`
}

func (Source) JSONSchemaConstraints() jsonschema.Constraints {
	return jsonschema.Constraints{Union: &jsonschema.TaggedUnion{Discriminator: "kind", Variants: []jsonschema.Variant{
		{Value: string(SourceBytes), Required: []string{"bytes"}},
		{
			Value: string(SourceURI), Required: []string{"uri"},
			Properties: map[string]jsonschema.Constraints{"uri": {Format: jsonschema.ResourceURIFormat}},
		},
		{Value: string(SourceReference), Required: []string{"ref"}},
	}}}
}

func (s Source) Validate() error {
	if !utf8.ValidString(s.URI) || !utf8.ValidString(s.Ref) {
		return fmt.Errorf("%w: URI and reference must be valid UTF-8", ErrInvalidSource)
	}
	fields := make([]string, 0, 3)
	if len(s.Bytes) != 0 {
		fields = append(fields, "bytes")
	}
	if s.URI != "" {
		fields = append(fields, "uri")
	}
	if s.Ref != "" {
		fields = append(fields, "ref")
	}

	if !sourceKinds.Matches(string(s.Kind), fields...) {
		return fmt.Errorf("%w: kind %q requires its matching payload only", ErrInvalidSource, s.Kind)
	}
	switch s.Kind {
	case SourceURI:
		return s.validateURI()
	case SourceReference:
		if strings.TrimSpace(s.Ref) == "" {
			return fmt.Errorf("%w: empty reference", ErrInvalidSource)
		}
	}
	return nil
}

func (s Source) validateURI() error {
	if !jsonschema.ValidResourceURI(s.URI) {
		return fmt.Errorf("%w: %q is not a valid resource URI", ErrInvalidSource, s.URI)
	}
	return nil
}

// Type is a media type without parameters, in lower case, such as image/png.
type Type string

// TopLevelType is the part of a [Type] before the slash, such as image.
type TopLevelType string

const (
	TopLevelText        TopLevelType = "text"
	TopLevelImage       TopLevelType = "image"
	TopLevelAudio       TopLevelType = "audio"
	TopLevelVideo       TopLevelType = "video"
	TopLevelApplication TopLevelType = "application"
)

const (
	typeSeparator = "/"
	dataURIScheme = "data:"
	dataURIBase64 = ";base64,"
)

func (t TopLevelType) Type(subtype string) Type {
	return Type(string(t) + typeSeparator + subtype)
}

// ParseType returns the Type of a MIME declaration without its parameters.
func ParseType(declaration string) (Type, error) {
	mediaType, err := jsonschema.ParseMediaType(declaration)
	if err != nil {
		return "", fmt.Errorf("%w: %q: %w", ErrInvalidMIME, declaration, err)
	}
	return Type(mediaType), nil
}

func (t Type) TopLevel() TopLevelType {
	topLevel, _, _ := strings.Cut(string(t), typeSeparator)
	return TopLevelType(topLevel)
}

func (t Type) Subtype() string {
	_, subtype, _ := strings.Cut(string(t), typeSeparator)
	return subtype
}

type Media struct {
	// MIME is empty when the source did not declare a media type. Use
	// RequireMIME where a protocol needs one.
	MIME     string       `json:"mime,omitzero" jsonschema:"format=media-type"`
	Source   Source       `json:"source"`
	ID       string       `json:"id,omitempty"`
	Name     string       `json:"name,omitempty"`
	Metadata metadata.Map `json:"metadata,omitzero"`
}

func (m *Media) Clone() *Media {
	if m == nil {
		return nil
	}
	clone := *m
	clone.Source.Bytes = slices.Clone(m.Source.Bytes)
	clone.Metadata = m.Metadata.Clone()
	return &clone
}

// NewBytes copies data.
func NewBytes(mimeType string, data []byte) (*Media, error) {
	m := &Media{
		MIME: mimeType,
		Source: Source{
			Kind:  SourceBytes,
			Bytes: slices.Clone(data),
		},
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return m, nil
}

// NewURI does not fetch uri. Whoever uses the media must be able to reach it.
func NewURI(mimeType, uri string) (*Media, error) {
	m := &Media{
		MIME: mimeType,
		Source: Source{
			Kind: SourceURI,
			URI:  uri,
		},
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return m, nil
}

// NewReference holds an identifier that only the provider that issued it can
// resolve.
func NewReference(mimeType, reference string) (*Media, error) {
	m := &Media{
		MIME: mimeType,
		Source: Source{
			Kind: SourceReference,
			Ref:  reference,
		},
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *Media) Validate() error {
	if m == nil {
		return ErrNilMedia
	}
	if !utf8.ValidString(m.MIME) {
		return fmt.Errorf("%w: must be valid UTF-8", ErrInvalidMIME)
	}
	if !utf8.ValidString(m.ID) || !utf8.ValidString(m.Name) {
		return errors.New("media: ID and name must be valid UTF-8")
	}
	if m.MIME != "" {
		if _, err := ParseType(m.MIME); err != nil {
			return err
		}
	}
	if err := m.Source.Validate(); err != nil {
		return err
	}
	return nil
}

// Type returns the declared type. It is empty when MIME declares none or is
// invalid.
func (m *Media) Type() Type {
	if m == nil || m.MIME == "" {
		return ""
	}
	mediaType, err := ParseType(m.MIME)
	if err != nil {
		return ""
	}
	return mediaType
}

func (m *Media) RequireMIME() error {
	if err := m.Validate(); err != nil {
		return err
	}
	if m.MIME == "" {
		return fmt.Errorf("%w: a declared MIME type is required", ErrInvalidMIME)
	}
	return nil
}

// Bytes returns the inline payload itself, not a copy.
func (m *Media) Bytes() ([]byte, error) {
	if m == nil {
		return nil, ErrNilMedia
	}
	if m.Source.Kind != SourceBytes {
		return nil, fmt.Errorf("%w: source kind is %q, not %q", ErrInvalidSource, m.Source.Kind, SourceBytes)
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return m.Source.Bytes, nil
}

func (m *Media) URI() (string, error) {
	if m == nil {
		return "", ErrNilMedia
	}
	if m.Source.Kind != SourceURI {
		return "", fmt.Errorf("%w: source kind is %q, not %q", ErrInvalidSource, m.Source.Kind, SourceURI)
	}
	if err := m.Validate(); err != nil {
		return "", err
	}
	return m.Source.URI, nil
}

// DataURI returns inline bytes as an RFC 2397 base64 data URI. It leaves out
// the parameters of MIME, because RFC 2397 admits no whitespace in them.
func (m *Media) DataURI() (string, error) {
	if err := m.RequireMIME(); err != nil {
		return "", err
	}
	if m.Source.Kind != SourceBytes {
		return "", fmt.Errorf("%w: source kind is %q, not %q", ErrInvalidSource, m.Source.Kind, SourceBytes)
	}
	prefix := dataURIScheme + string(m.Type()) + dataURIBase64
	var uri strings.Builder
	uri.Grow(len(prefix) + base64.StdEncoding.EncodedLen(len(m.Source.Bytes)))
	uri.WriteString(prefix)
	encoder := base64.NewEncoder(base64.StdEncoding, &uri)
	_, err := encoder.Write(m.Source.Bytes)
	if err = errors.Join(err, encoder.Close()); err != nil {
		return "", err
	}
	return uri.String(), nil
}

// URL returns the source URI, or a data URI of inline bytes. A reference has
// none.
func (m *Media) URL() (string, error) {
	if m == nil {
		return "", ErrNilMedia
	}
	switch m.Source.Kind {
	case SourceURI:
		return m.URI()
	case SourceBytes:
		return m.DataURI()
	default:
		return "", fmt.Errorf("%w: source kind %q has no URL", ErrInvalidSource, m.Source.Kind)
	}
}

func (m *Media) Reference() (string, error) {
	if m == nil {
		return "", ErrNilMedia
	}
	if m.Source.Kind != SourceReference {
		return "", fmt.Errorf("%w: source kind is %q, not %q", ErrInvalidSource, m.Source.Kind, SourceReference)
	}
	if err := m.Validate(); err != nil {
		return "", err
	}
	return m.Source.Ref, nil
}

func (m *Media) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := m.Validate(); err != nil {
		return err
	}
	return jsoncodec.Encode(encoder, (*wireMedia)(m))
}

func (m *Media) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	decoded, err := jsoncodec.Decode[wireMedia](decoder)
	if err != nil {
		return fmt.Errorf("media: decode: %w", err)
	}
	candidate := Media(decoded)
	if err := candidate.Validate(); err != nil {
		return err
	}
	*m = candidate
	return nil
}

type wireMedia Media

func (Media) JSONSchemaModel() any { return wireMedia{} }
