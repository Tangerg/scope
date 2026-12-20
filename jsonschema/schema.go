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

// Modeler is implemented by values whose encoding/json/v2 representation is
// described by a separate typed model. Implementations must use a value
// receiver; nested and recursive models share one schema definition set. Each
// domain type retains its own constraints, so sharing a wire model never couples
// unrelated domain rules.
type Modeler interface {
	// JSONSchemaModel returns a non-nil typed value whose encoding/json/v2 wire shape
	// exactly matches the receiver's custom encoding. The concrete model type is
	// part of the schema contract and must remain stable across calls. A pointer
	// model also admits null, for a receiver that encodes its zero value as null.
	JSONSchemaModel() any
}

// Enumerator is implemented by named string types whose JSON value is one of a
// fixed set, so the schema derives the enum from the type that owns the
// vocabulary instead of restating it in field tags. Use a value receiver.
type Enumerator interface {
	JSONSchemaEnum() []string
}

// Patterned is implemented by named string types constrained to a regular
// expression, so the schema derives the pattern from the type that owns the
// rule instead of restating it in field tags. Use a value receiver.
type Patterned interface {
	JSONSchemaPattern() string
}

// Constrained projects domain-owned limits onto a type or its JSON properties.
// Runtime validation and schema generation must derive from the same declarations.
// Implementations use a value receiver.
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

// Schema is an immutable, compiled JSON Schema. Its zero value is invalid and
// successfully constructed values are safe for concurrent validation.
type Schema struct {
	// Equal compares canonical bytes even across independent compilations.
	_ [0]func()
	*document
}

// WeakSchema lets derived values remember their contract without extending
// the lifetime of the compiled validator.
type WeakSchema struct{ ref weak.Pointer[document] }

// Weak returns a non-owning reference to the compiled contract.
func (s Schema) Weak() WeakSchema { return WeakSchema{ref: weak.Make(s.document)} }

// Value returns the zero Schema after collection. Compare live contracts
// with [Schema.Equal], including when compiled independently.
func (w WeakSchema) Value() Schema { return Schema{document: w.ref.Value()} }

type document struct {
	publish  sync.Once
	raw      json.RawMessage
	rootType string
	compiled *validation.Schema // nil for documents with no instance assertions
}

// A schema used only for validation needs no wire lookup or cleanup.
func (d *document) wire() json.RawMessage {
	d.publish.Do(func() { sharedDocuments.publish(d) })
	return d.raw
}

var (
	derivedByType   sync.Map // reflect.Type -> func() (Schema, error)
	sharedDocuments = documentIndex{seed: maphash.MakeSeed()}
)

// A wire round trip may reuse a live schema. Neither the compiled validator
// nor a copy of an external document belongs to the process-wide index.
type documentIndex struct {
	seed maphash.Seed
	live sync.Map // uint64 -> WeakSchema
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
	// A delayed cleanup must never evict a newer publication of the same key.
	runtime.AddCleanup(doc, func(key uint64) { d.live.CompareAndDelete(key, ref) }, key)
}

// For derives and compiles the JSON Schema contract for T. It follows
// encoding/json/v2 field names and options and the invopop/jsonschema tag dialect.
// Structs reject additional properties by default. Machine numeric bounds and
// byte encoding and length constraints survive wider semantic field tags.
// Tags cannot replace a wire type or reference: Go types and Modeler own the
// wire shape. The nullable tag adds null idempotently without changing existing
// unions; ordinary field constraints and annotations remain supported.
// The root is published inline with its complete wire shape, and $defs keeps
// only the named types it references, labeled by Go type name and qualified
// by package path elements only where names collide. Renaming or moving a type
// can change its canonical schema and any deployment identities derived from it.
// Modeler reference chains retain each domain constraint as an intersection.
// A text codec without a JSON codec derives a string. Other custom encodings
// require Modeler, except standard-library types with known
// wire contracts and Schema's owned boolean-or-object document shape. Schema
// documents still pass through Parse for semantic validation and compilation.
// A string tag requires a custom encoding and Modeler: numeric constraints do
// not constrain JSON strings, and other ordinary types reject this tag in JSON v2.
// Field-specific format tags are not inferred. An enclosing custom codec must
// own that representation and project its format-free wire model.
// Embedded ordinary structs follow JSON v2 field precedence. A schema-owning
// type must keep a named JSON property or use an explicit enclosing wire model;
// embedding cannot silently discard its Modeler or constraint contract. Embedded
// map fallbacks and a literal hyphen member name require an explicit schema.
// Unsupported layouts fail before publishing a contract.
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

// Parse validates, compiles, and takes ownership of one self-contained JSON Schema
// document. References may resolve within the document or to standard metaschemas;
// implicit loading of external resources is prohibited. An exact wire match
// can reuse a live, previously exported contract. Compilation errors report
// ErrInvalid and the compiler's diagnostic without exposing its rules.
func Parse(raw []byte) (Schema, error) {
	if len(raw) > maxDocumentBytes {
		return Schema{}, fmt.Errorf("%w: document exceeds %d bytes", ErrInvalid, maxDocumentBytes)
	}
	if schema := sharedDocuments.lookup(raw); schema.Valid() {
		return schema, nil
	}
	// Minimal formatting and object ordering never expand the input.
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
	// The compiler recognizes true and {}. A document containing only its
	// dialect (including For[any]) has the same instance contract. Still
	// compile it first so the declared dialect is admitted by the compiler.
	root, _ := value.(map[string]any)
	doc := &document{raw: normalized, compiled: compiled}
	if compiled.Bool != nil && *compiled.Bool || len(root) == 1 && root["$schema"] != nil {
		doc.compiled = nil
	}
	doc.rootType, _ = root["type"].(string)
	return Schema{document: doc}, nil
}

// MustParse is Parse for documents fixed at compile time; it panics on error.
func MustParse(raw []byte) Schema {
	schema, err := Parse(raw)
	if err != nil {
		panic(err)
	}
	return schema
}

// JSON returns a detached copy of the schema document. Pass this value to
// SDKs that use their own encoders. Schema itself implements [encoding/json/v2.MarshalerTo]
// through a pointer receiver.
func (s Schema) JSON() json.RawMessage {
	if !s.Valid() {
		return nil
	}
	return bytes.Clone(s.wire())
}

// Type is the root's single "type" keyword, or empty when the root declares
// none or several.
func (s Schema) Type() string {
	if !s.Valid() {
		return ""
	}
	return s.rootType
}

// IsObjectDocument distinguishes a schema object from a boolean schema.
// Type describes accepted instances instead.
func (s Schema) IsObjectDocument() bool {
	return s.Valid() && jsontext.Value(s.raw).Kind() == jsontext.KindBeginObject
}

func (s Schema) Valid() bool { return s.document != nil }

// Equal compares valid schemas by their canonical JSON contract.
func (s Schema) Equal(other Schema) bool {
	return s.Valid() && other.Valid() && bytes.Equal(s.raw, other.raw)
}

// Validate requires one RFC 7493 JSON document and validates it against the
// compiled schema without rounding JSON numbers through floating-point values.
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

// SkipValue checks syntax, duplicate names and UTF-8 without allocating
// an object tree. Unmarshal still requires one complete document.
type documentSyntax struct{}

func (*documentSyntax) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return decoder.SkipValue()
}

func (s *Schema) MarshalJSONTo(encoder *jsontext.Encoder) error {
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
