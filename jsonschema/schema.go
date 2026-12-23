package jsonschema

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"hash/maphash"
	"reflect"
	"runtime"
	"strconv"
	"sync"
	"weak"

	reflection "github.com/invopop/jsonschema"
	validation "github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

const (
	maxDocumentBytes  = 1 << 20
	definitionPrefix  = "#/$defs/"
	resourceURL       = "urn:scope:json-schema"
	schemaTypeNull    = "null"
	schemaTypeString  = "string"
	schemaTypeNumber  = "number"
	schemaTypeInteger = "integer"
	schemaTypeBoolean = "boolean"
	schemaTypeObject  = "object"
	ipv4Format        = "ipv4"
	ipv6Format        = "ipv6"
)

var (
	ErrInvalid                = errors.New("jsonschema: invalid schema")
	ErrValidation             = errors.New("jsonschema: instance validation failed")
	ErrUnsupportedStringTag   = errors.New("jsonschema: string tag requires a custom encoding and JSONSchemaModel")
	ErrUnsupportedFormatTag   = errors.New("jsonschema: format tag requires a custom encoding and JSONSchemaModel")
	ErrUnsupportedFieldLayout = errors.New("jsonschema: unsupported JSON field layout")
)

// Modeler is implemented by a type whose JSON differs from its Go type.
type Modeler interface {
	// JSONSchemaModel returns a value of another type whose encoding/json/v2
	// encoding has the same shape. Its type must be the same in every call. A
	// pointer also allows null, for a receiver that encodes its zero value as
	// null.
	JSONSchemaModel() any
}

// Enumerator is implemented by a string type that has a fixed set of values.
type Enumerator interface {
	JSONSchemaEnum() []string
}

// Patterned is implemented by a string type whose values match a regular
// expression.
type Patterned interface {
	JSONSchemaPattern() string
}

// Constrained is implemented by a type that limits its value or its JSON
// properties.
type Constrained interface{ JSONSchemaConstraints() Constraints }

type Constraints struct {
	Format     string
	Minimum    *float64
	Maximum    *float64
	MinLength  *uint64
	MaxLength  *uint64
	MinItems   *uint64
	MaxItems   *uint64
	Properties map[string]Constraints
	Union      *TaggedUnion
}

func (c Constraints) schema(shape *reflection.Schema, definitions reflection.Definitions) (*reflection.Schema, error) {
	schema := &reflection.Schema{
		Format:    c.Format,
		MinLength: c.MinLength, MaxLength: c.MaxLength,
		MinItems: c.MinItems, MaxItems: c.MaxItems,
	}
	if c.Minimum != nil {
		schema.Minimum = json.Number(strconv.FormatFloat(*c.Minimum, 'g', -1, 64))
	}
	if c.Maximum != nil {
		schema.Maximum = json.Number(strconv.FormatFloat(*c.Maximum, 'g', -1, 64))
	}
	if len(c.Properties) == 0 && c.Union == nil {
		return schema, nil
	}
	shape, err := nonNullShape(shape, definitions)
	if err != nil {
		return nil, err
	}
	if c.Union != nil {
		schema.AnyOf, err = c.Union.schema(shape, definitions)
		if err != nil {
			return nil, err
		}
	}
	if len(c.Properties) == 0 {
		return schema, nil
	}
	schema.Properties = reflection.NewProperties()
	for name, constraint := range c.Properties {
		if shape == nil || shape.Properties == nil {
			return nil, fmt.Errorf("constraint names unknown property %q", name)
		}
		property, exists := shape.Properties.Get(name)
		if !exists {
			return nil, fmt.Errorf("constraint names unknown property %q", name)
		}
		projected, err := constraint.schema(property, definitions)
		if err != nil {
			return nil, err
		}
		schema.Properties.Set(name, projected)
	}
	return schema, nil
}

// Schema is a compiled JSON Schema. The zero value is invalid. It is safe for
// concurrent use.
type Schema struct {
	_ [0]func()
	*document
}

// WeakSchema refers to a Schema without keeping it in memory.
type WeakSchema struct{ ref weak.Pointer[document] }

func (s Schema) Weak() WeakSchema { return WeakSchema{ref: weak.Make(s.document)} }

// Value returns the Schema, or the zero Schema once it has been collected.
func (w WeakSchema) Value() Schema { return Schema{document: w.ref.Value()} }

type document struct {
	publish  sync.Once
	raw      json.RawMessage
	rootType string
	compiled *validation.Schema
}

func (d *document) wire() json.RawMessage {
	d.publish.Do(func() { sharedDocuments.publish(d) })
	return d.raw
}

var (
	derivedByType   sync.Map
	sharedDocuments = documentIndex{seed: maphash.MakeSeed()}
)

type documentIndex struct {
	seed maphash.Seed
	live sync.Map
}

func (d *documentIndex) lookup(raw []byte) Schema {
	stored, ok := d.live.Load(maphash.Bytes(d.seed, raw))
	if !ok {
		return Schema{}
	}
	contract := stored.(WeakSchema).Value()
	if !contract.Valid() || !bytes.Equal(contract.raw, raw) {
		return Schema{}
	}
	return contract
}

func (d *documentIndex) publish(doc *document) {
	key := maphash.Bytes(d.seed, doc.raw)
	ref := Schema{document: doc}.Weak()
	d.live.Store(key, ref)
	runtime.AddCleanup(doc, func(key uint64) { d.live.CompareAndDelete(key, ref) }, key)
}

// For returns the JSON Schema of T's encoding/json/v2 encoding. An object
// allows no unknown properties, and a number or byte string keeps the bounds of
// its Go type.
//
// Struct tags follow github.com/invopop/jsonschema. They can narrow the bounds
// of a Go type but not widen them, and they cannot change its JSON type or
// refer to another schema.
//
// A type describes itself through [Modeler], [Enumerator], [Patterned], and
// [Constrained]. For calls their methods on the zero value, so they need value
// receivers. A type with its own JSON encoding needs a Modeler, except
// [time.Time], [net.IP], [json.RawMessage], [json.Number], [Schema], and a string
// type that is an Enumerator or Patterned. A type that has only a text encoding
// is a string.
//
// For refuses
//
//   - a [time.Duration], which encoding/json/v2 does not encode,
//   - a field with the format option, and one with the string option unless its
//     type has a Modeler and its own encoding,
//   - an embedded map, and an embedded struct that has its own encoding or
//     describes itself, and
//   - a member named "-".
//
// $defs names each type after its Go type, with as many elements of the package
// path as tell equal names apart. Renaming or moving a type therefore changes
// the schema.
func For[T any]() (Schema, error) {
	typeOf := reflect.TypeFor[T]()
	load, ok := derivedByType.Load(typeOf)
	if !ok {
		load, _ = derivedByType.LoadOrStore(typeOf, sync.OnceValues(func() (Schema, error) {
			schema, err := deriveSchema(typeOf)
			if err != nil {
				derivedByType.Delete(typeOf)
			}
			return schema, err
		}))
	}
	return load.(func() (Schema, error))()
}

func deriveSchema(typeOf reflect.Type) (Schema, error) {
	definition, err := reflectType(typeOf)
	if err != nil {
		return Schema{}, fmt.Errorf("%w: derive %v: %w", ErrInvalid, typeOf, err)
	}
	raw, err := jsonv2.Marshal(definition)
	if err != nil {
		return Schema{}, fmt.Errorf("%w: encode derived schema: %w", ErrInvalid, err)
	}
	return Parse(raw)
}

// Parse compiles one self-contained JSON Schema document, which is Draft
// 2020-12 unless it names another draft. A reference may lead into the document
// or to a standard metaschema; nothing else is loaded. An error is an
// [ErrInvalid].
func Parse(raw []byte) (Schema, error) {
	if len(raw) > maxDocumentBytes {
		return Schema{}, fmt.Errorf("%w: document exceeds %d bytes", ErrInvalid, maxDocumentBytes)
	}
	if schema := sharedDocuments.lookup(raw); schema.Valid() {
		return schema, nil
	}
	normalized, err := jsontext.AppendFormat(nil, raw, jsontext.ReorderRawObjects(true))
	if err != nil {
		return Schema{}, fmt.Errorf("%w: document is not valid RFC 7493 JSON: %w", ErrInvalid, err)
	}
	if schema := sharedDocuments.lookup(normalized); schema.Valid() {
		return schema, nil
	}
	value, err := jsoncodec.Unmarshal[any](normalized)
	if err != nil {
		return Schema{}, fmt.Errorf("%w: decode: %w", ErrInvalid, err)
	}
	compiler := validation.NewCompiler()
	compiler.UseLoader(nil)
	compiler.DefaultDraft(validation.Draft2020)
	compiler.AssertFormat()
	registerFormats(compiler)
	if err = compiler.AddResource(resourceURL, value); err != nil {
		return Schema{}, fmt.Errorf("%w: add resource: %s", ErrInvalid, err.Error())
	}
	compiled, err := compiler.Compile(resourceURL)
	if err != nil {
		return Schema{}, fmt.Errorf("%w: compile: %s", ErrInvalid, err.Error())
	}
	root, _ := value.(map[string]any)
	doc := &document{raw: normalized, compiled: compiled}
	if compiled.Bool != nil && *compiled.Bool || len(root) == 1 && root["$schema"] != nil {
		doc.compiled = nil
	}
	doc.rootType, _ = root["type"].(string)
	return Schema{document: doc}, nil
}

// MustParse is like [Parse] but panics on an error, for documents known at
// compile time.
func MustParse(raw []byte) Schema {
	schema, err := Parse(raw)
	if err != nil {
		panic(err)
	}
	return schema
}

// JSON returns a copy of the document, compact and with sorted members, or nil
// for the zero Schema.
func (s Schema) JSON() json.RawMessage {
	if !s.Valid() {
		return nil
	}
	return bytes.Clone(s.wire())
}

// Type returns the type keyword of the root, or "" if it is absent or a list.
func (s Schema) Type() string {
	if !s.Valid() {
		return ""
	}
	return s.rootType
}

// IsObjectDocument reports whether the document is an object rather than true
// or false.
func (s Schema) IsObjectDocument() bool {
	return s.Valid() && jsontext.Value(s.raw).Kind() == jsontext.KindBeginObject
}

func (s Schema) Valid() bool { return s.document != nil }

// Equal reports whether both schemas are valid and have the same [Schema.JSON].
func (s Schema) Equal(other Schema) bool {
	return s.Valid() && other.Valid() && bytes.Equal(s.raw, other.raw)
}

// Validate returns a [ValidationError] unless raw is one RFC 7493 JSON value
// that satisfies the schema.
func (s Schema) Validate(raw []byte) error {
	if !s.Valid() {
		return ErrInvalid
	}
	if s.compiled == nil {
		_, err := jsoncodec.Unmarshal[documentSyntax](raw)
		return instanceSyntaxError(err)
	}
	value, err := jsoncodec.Unmarshal[any](raw)
	if err != nil {
		return instanceSyntaxError(err)
	}
	if err := s.compiled.Validate(value); err != nil {
		return newValidationError(err)
	}
	return nil
}

type documentSyntax struct{}

func (*documentSyntax) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return decoder.SkipValue()
}

func (s Schema) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if !s.Valid() {
		return ErrInvalid
	}
	return jsoncodec.WriteValue(encoder, s.wire())
}

func (s *Schema) UnmarshalJSON(raw []byte) error {
	parsed, err := Parse(raw)
	if err != nil {
		return err
	}
	*s = parsed
	return nil
}
