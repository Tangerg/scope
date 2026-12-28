package vectorstore

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vector"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// SpaceID names the pair of encoders, with their preprocessing and model
// revisions, that produced the vectors of documents and queries. Equal widths
// do not make two spaces compatible.
type SpaceID string

// SpaceStorageKeyPrefix starts every StorageKey, so that a store recognizes the
// marker of any space in a native schema.
const SpaceStorageKeyPrefix = "sv_"

var (
	ErrIncompatibleSpace = errors.New("vectorstore: incompatible vector space")
	ErrUnsupportedFilter = errors.New("vectorstore: metadata predicate cannot be executed natively")
)

// StorageKey returns a digest of s that is a valid SQL identifier, for a native
// schema that restricts names.
func (s SpaceID) StorageKey() string {
	digest := sha256.Sum256([]byte(s))
	return SpaceStorageKeyPrefix + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(digest[:]))
}

func (s SpaceID) Validate() error {
	if s == "" || !utf8.ValidString(string(s)) || strings.TrimSpace(string(s)) != string(s) {
		return fmt.Errorf("%w: a nonblank, unpadded UTF-8 space ID is required", ErrIncompatibleSpace)
	}
	return nil
}

func (s SpaceID) Require(expected SpaceID) error {
	if err := s.Validate(); err != nil {
		return err
	}
	if s != expected {
		return fmt.Errorf("%w: requested %q, bound %q", ErrIncompatibleSpace, s, expected)
	}
	return nil
}

// RequireWidth rejects coordinates whose width differs from that of the store.
func RequireWidth[T float32 | float64](values vector.Coordinates[T], width int) error {
	if len(values) != width {
		return fmt.Errorf("%w: %d coordinates for native width %d", ErrIncompatibleSpace, len(values), width)
	}
	return nil
}

// RequireDirection rejects a vector of zeros, which a cosine index cannot
// compare.
func RequireDirection[T float32 | float64](values vector.Coordinates[T]) error {
	if err := values.ValidateDirection(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidRequest, err)
	}
	return nil
}

// Narrow converts coordinates for a store that holds width components in single
// precision. It rejects a component that overflows; one that is too small
// becomes zero.
func Narrow(values vector.Coordinates[float64], width int) (vector.Coordinates[float32], error) {
	if err := RequireWidth(values, width); err != nil {
		return nil, err
	}
	narrowed := make(vector.Coordinates[float32], len(values))
	for index, value := range values {
		narrowed[index] = float32(value)
	}
	if err := narrowed.Validate(); err != nil {
		return nil, fmt.Errorf("%w: single precision: %w", ErrInvalidRequest, err)
	}
	return narrowed, nil
}

// Record is a document with its embedding.
type Record struct {
	Document *document.Document          `json:"document"`
	Values   vector.Coordinates[float64] `json:"values"`
}

func (r Record) Validate() error {
	if err := ValidateDocument(r.Document); err != nil {
		return err
	}
	if err := r.Values.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidRequest, err)
	}
	return nil
}

func (r *Record) MarshalJSONTo(encoder *jsontext.Encoder) error {
	err := validateStorage(r.Document)
	if err == nil {
		err = jsoncodec.Encode(encoder, (*wireRecord)(r))
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidRequest, storedError(err))
	}
	return nil
}

func (r *Record) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	err := jsoncodec.Admit(decoder, (*wireRecord)(r), ErrInvalidRequest, "vector record", func(value *wireRecord) error {
		if err := validateStorage(value.Document); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidRequest, err)
		}
		return requireCoordinates(value.Values)
	})
	return storedError(err)
}

func requireCoordinates(values vector.Coordinates[float64]) error {
	if values == nil {
		return fmt.Errorf("%w: %w: values required", ErrInvalidRequest, vector.ErrInvalidCoordinates)
	}
	return nil
}

// Batch holds records of one encoder space.
type Batch struct {
	Space   SpaceID  `json:"space"`
	Records []Record `json:"records"`
}

func (b *Batch) Clone() *Batch {
	if b == nil {
		return nil
	}
	clone := &Batch{Space: b.Space, Records: make([]Record, len(b.Records))}
	for index, record := range b.Records {
		clone.Records[index] = Record{Document: record.Document.Clone(), Values: slices.Clone(record.Values)}
	}
	return clone
}

func (b *Batch) ValidateFor(space SpaceID) error {
	if err := b.requireRecords(); err != nil {
		return err
	}
	if err := b.Space.Require(space); err != nil {
		return err
	}
	for i, record := range b.Records {
		if err := record.Validate(); err != nil {
			return fmt.Errorf("%w: records[%d]: %w", ErrInvalidRequest, i, err)
		}
	}
	return b.validateLayout()
}

func (b *Batch) requireRecords() error {
	if b == nil || len(b.Records) == 0 {
		return fmt.Errorf("%w: empty vector batch", ErrInvalidRequest)
	}
	return nil
}

func (b *Batch) validateLayout() error {
	if len(b.Records) < 2 {
		return nil
	}
	seen := make(documentIDs, len(b.Records))
	for i, record := range b.Records {
		if err := seen.add(record.Document, i); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidRequest, err)
		}
		if len(record.Values) != len(b.Records[0].Values) {
			return fmt.Errorf("%w: mixed vector dimensions", ErrInvalidRequest)
		}
	}
	return nil
}

// Query asks for the records nearest to Values. LexicalText is only allowed in
// hybrid mode.
type Query struct {
	Space       SpaceID                     `json:"space"`
	Values      vector.Coordinates[float64] `json:"values"`
	LexicalText string                      `json:"lexical_text,omitzero"`
	Options     SearchOptions               `json:"options,omitzero"`
}

func (q *Query) ValidateFor(space SpaceID) error {
	if q == nil {
		return fmt.Errorf("%w: nil vector query", ErrInvalidRequest)
	}
	if err := q.Space.Require(space); err != nil {
		return err
	}
	if err := q.Values.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidRequest, err)
	}
	return q.Options.ValidateQuery(q.LexicalText)
}

type Upserter interface {
	// Upsert validates and encodes the whole batch before the first native
	// write, and does not keep it. A write that fails after that returns a
	// [WriteError].
	Upsert(context.Context, *Batch) error
}

type Querier interface {
	Query(context.Context, *Query) (*SearchResponse, error)
}

func (b *Batch) MarshalJSONTo(encoder *jsontext.Encoder) error {
	wire := (*wireBatch)(b)
	if err := wire.validate(); err != nil {
		return err
	}
	return jsoncodec.Encode(encoder, wire)
}

func (b *Batch) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return jsoncodec.Admit(decoder, (*wireBatch)(b), ErrInvalidRequest, "vector batch", (*wireBatch).validate)
}

func (q *Query) MarshalJSONTo(encoder *jsontext.Encoder) error {
	wire := (*wireQuery)(q)
	if err := wire.validate(); err != nil {
		return err
	}
	if err := jsoncodec.Encode(encoder, wire); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidRequest, err)
	}
	return nil
}

func (q *Query) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return jsoncodec.Admit(decoder, (*wireQuery)(q), ErrInvalidRequest, "vector query", func(value *wireQuery) error {
		if err := requireCoordinates(value.Values); err != nil {
			return err
		}
		return value.validate()
	})
}

type wireRecord Record

func (Record) JSONSchemaModel() any { return wireRecord{} }

type wireBatch Batch

func (w *wireBatch) validate() error {
	batch := (*Batch)(w)
	if err := batch.requireRecords(); err != nil {
		return err
	}
	if err := w.Space.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidRequest, err)
	}
	return batch.validateLayout()
}

func (Batch) JSONSchemaModel() any { return wireBatch{} }

type wireQuery Query

func (w *wireQuery) validate() error {
	if err := w.Space.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidRequest, err)
	}
	return w.Options.validateLexicalText(w.LexicalText)
}

func (Query) JSONSchemaModel() any { return wireQuery{} }
