package document

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/internal/wirejson"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
)

var ErrInvalidDocument = errors.New("document: invalid document")

// Document is the canonical content carrier. Clone detaches all mutable
// fields so indexing and retrieval can retain the snapshot.
type Document struct {
	ID string `json:"id,omitempty"`

	Text string `json:"text,omitempty"`

	Media *media.Media `json:"media,omitzero"`

	Metadata metadata.Map `json:"metadata,omitzero"`

	Provenance *Provenance `json:"provenance,omitzero"`
}

func (d *Document) Clone() *Document {
	if d == nil {
		return nil
	}
	clone := *d
	clone.Media = d.Media.Clone()
	clone.Metadata = d.Metadata.Clone()
	clone.Provenance = d.Provenance.Clone()
	return &clone
}

func (d *Document) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := d.Validate(); err != nil {
		return err
	}
	return wirejson.Encode(encoder, (*wireDocument)(d))
}

func (d *Document) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return wirejson.Admit(decoder, (*wireDocument)(d), ErrInvalidDocument, "document", func(value *wireDocument) error {
		return (*Document)(value).Validate()
	})
}

// NewDocument requires text or media; their agreement remains the caller's
// responsibility.
func NewDocument(text string, payload *media.Media) (*Document, error) {
	doc := &Document{
		Text:  text,
		Media: payload,
	}
	if err := doc.Validate(); err != nil {
		return nil, fmt.Errorf("document: create: %w", err)
	}
	return doc, nil
}

func (d *Document) Validate() error {
	if d == nil {
		return fmt.Errorf("%w: receiver is nil", ErrInvalidDocument)
	}
	if d.Text == "" && d.Media == nil {
		return fmt.Errorf("%w: text or media is required", ErrInvalidDocument)
	}
	if !utf8.ValidString(d.ID) {
		return fmt.Errorf("%w: ID is not valid UTF-8", ErrInvalidDocument)
	}
	if !utf8.ValidString(d.Text) {
		return fmt.Errorf("%w: text is not valid UTF-8", ErrInvalidDocument)
	}
	if d.Media != nil {
		if err := d.Media.Validate(); err != nil {
			return fmt.Errorf("%w: media: %w", ErrInvalidDocument, err)
		}
	}
	if err := d.Provenance.Validate(); err != nil {
		return err
	}
	return nil
}

type wireDocument Document

func (Document) JSONSchemaModel() any { return wireDocument{} }

// MarshalStoredMetadata encodes the document's business facts and optional
// provenance in one native JSON cell. Native filter projections must still
// be built from d.Metadata, never by indexing this physical representation.
func (d *Document) MarshalStoredMetadata() ([]byte, error) {
	if d == nil {
		return nil, ErrInvalidDocument
	}
	if err := ValidateStoredMetadata(d.Metadata); err != nil {
		return nil, err
	}
	if d.Provenance == nil {
		return jsonv2.Marshal(&d.Metadata)
	}
	if err := d.Provenance.Validate(); err != nil {
		return nil, err
	}
	cell := d.Metadata.Clone()
	if err := cell.Set(StoredProvenanceKey, storedOrigin{d.Provenance, d.Metadata.IsZero()}); err != nil {
		return nil, err
	}
	return jsonv2.Marshal(&cell)
}

// UnmarshalStoredMetadata restores both fields without changing the document's
// identity or content. Invalid native data leaves the document untouched. The
// raw cell may separately be retained as the backend's conditional-write token.
func (d *Document) UnmarshalStoredMetadata(data []byte) error {
	if d == nil {
		return ErrInvalidDocument
	}
	var facts metadata.Map
	if err := jsonv2.Unmarshal(data, &facts); err != nil {
		return err
	}
	var origin storedOrigin
	if raw := facts.Raw(StoredProvenanceKey); raw != nil {
		if err := jsonv2.Unmarshal(raw, &origin, jsonv2.RejectUnknownMembers(true)); err != nil {
			return fmt.Errorf("%w: invalid stored provenance: %w", ErrInvalidDocument, err)
		}
		if origin.Provenance == nil {
			return fmt.Errorf("%w: absent stored provenance", ErrInvalidDocument)
		}
		if err := origin.Provenance.Validate(); err != nil {
			return fmt.Errorf("%w: stored provenance: %w", ErrInvalidDocument, err)
		}
		facts.Delete(StoredProvenanceKey)
		if origin.NullMetadata {
			if facts.Len() > 0 {
				return fmt.Errorf("%w: fields contradict null business metadata", ErrInvalidDocument)
			}
			facts = metadata.Map{}
		}
	}
	d.Metadata, d.Provenance = facts, origin.Provenance
	return nil
}
