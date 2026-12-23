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

// SpaceID identifies the Host's immutable pairing of document and query
// encoders (including preprocessing and model revisions). Coordinates do not
// reveal this identity, and equal dimensions do not establish compatibility.
type SpaceID string

// SpaceStorageKeyPrefix reserves a namespace so adapters can detect every
// declared binding, including a second constraint for a conflicting space.
const SpaceStorageKeyPrefix = "sv_"

var ErrIncompatibleSpace = errors.New("vectorstore: incompatible vector space")
var ErrUnsupportedFilter = errors.New("vectorstore: metadata predicate cannot be executed natively")

// StorageKey is a compact SQL-identifier-safe projection for physical schemas
// with length or character restrictions. Its input is the declared Host binding,
// not the model name, embedding coordinates, or executable code.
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

// Require rejects requests for a different physical index binding.
func (s SpaceID) Require(expected SpaceID) error {
	if err := s.Validate(); err != nil {
		return err
	}
	if s != expected {
		return fmt.Errorf("%w: requested %q, bound %q", ErrIncompatibleSpace, s, expected)
	}
	return nil
}

// RequireWidth rejects request coordinates whose width differs from the width
// of the vectors a store holds: they cannot come from the space the store is
// bound to, although equal widths alone never establish that they do.
func RequireWidth[T float32 | float64](values vector.Coordinates[T], width int) error {
	if len(values) != width {
		return fmt.Errorf("%w: %d coordinates for native width %d", ErrIncompatibleSpace, len(values), width)
	}
	return nil
}

// RequireDirection rejects a request vector whose components are all zero. A
// cosine index compares directions, and a zero vector has none.
func RequireDirection[T float32 | float64](values vector.Coordinates[T]) error {
	if err := values.ValidateDirection(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidRequest, err)
	}
	return nil
}

// Narrow admits request coordinates to a store that holds width components in
// single precision. A component beyond that range has no native form; one too
// small for it rounds to zero like every other loss of precision.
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

// Record associates an indexed document with already-computed coordinates.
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

// Batch contains records from exactly one encoder space. Upsert borrows these
// records for the duration of the call; it must not retain mutable input.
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

// Query carries precomputed coordinates. LexicalText is only meaningful in
// native hybrid mode: stores must not silently run a different search.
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

// Upserter writes precomputed vectors without invoking an embedding model.
type Upserter interface {
	// Upsert validates and encodes the complete batch before the first native
	// write. A write that fails after that returns a [WriteError].
	Upsert(context.Context, *Batch) error
}

// Querier ranks precomputed vectors without invoking an embedding model.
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
