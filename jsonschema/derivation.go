package jsonschema

import (
	"encoding"
	"encoding/base64"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	reflection "github.com/invopop/jsonschema"
	"github.com/samber/lo"

	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// derivation owns the definition set across nested wire projections. A model's
// placeholder exists before reflecting its wire type so recursive references
// retain the domain identity instead of re-entering its model method. Inline
// wire projections retain their constraint sources when a domain copies them.
type derivation struct {
	definitions       reflection.Definitions
	sources           map[string]reflect.Type
	projections       map[reflect.Type]*reflection.Schema
	constraintSources map[*reflection.Schema][]reflect.Type
}

func reflectType(typeOf reflect.Type) (definition *reflection.Schema, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			if cause, ok := recovered.(error); ok {
				err = fmt.Errorf("unsupported type: %w", cause)
			} else {
				err = fmt.Errorf("unsupported type: %v", recovered)
			}
		}
	}()
	derivation := &derivation{
		definitions:       make(reflection.Definitions),
		sources:           make(map[string]reflect.Type),
		projections:       make(map[reflect.Type]*reflection.Schema),
		constraintSources: make(map[*reflection.Schema][]reflect.Type),
	}
	return derivation.derive(typeOf)
}

func (d *derivation) derive(typeOf reflect.Type) (*reflection.Schema, error) {
	root := d.reflect(typeOf)
	path, err := wireShapePath(root, d.definitions)
	if err != nil {
		return nil, err
	}
	if len(path) == 0 {
		return nil, errors.New("root model has no wire shape")
	}
	for definition, sources := range d.constraintSources {
		if _, err := nonNullShape(definition, d.definitions); err != nil {
			return nil, fmt.Errorf("types %v: %w", sources, err)
		}
	}
	if err := d.applyConstraints(); err != nil {
		return nil, err
	}
	return d.publish(d.rootSchema(path)), nil
}

// publish turns the derived tree into the published document: keyword
// overlays fold into their owners, definitions the root never reaches are
// dropped, and the rest are named after their Go types. Every step preserves
// the set of valid instances.
func (d *derivation) publish(root *reflection.Schema) *reflection.Schema {
	nodes, reached := d.reach(root)
	for _, node := range nodes {
		flatten(node)
	}
	labels := definitionLabels(reached, d.sources)
	for _, node := range nodes {
		if name, local := strings.CutPrefix(node.Ref, definitionPrefix); local {
			node.Ref = definitionPrefix + labels[name]
		}
	}
	root.Definitions = nil
	if len(reached) > 0 {
		root.Definitions = make(reflection.Definitions, len(reached))
		for _, name := range reached {
			root.Definitions[labels[name]] = d.definitions[name]
		}
	}
	root.Version = reflection.Version
	return root
}

// reach lists every schema node reachable from root, following references
// into the derivation's definitions, and the definitions it entered.
func (d *derivation) reach(root *reflection.Schema) ([]*reflection.Schema, []string) {
	var nodes []*reflection.Schema
	var reached []string
	visited := make(map[*reflection.Schema]struct{})
	entered := make(map[string]struct{})
	var visit func(*reflection.Schema)
	visit = func(node *reflection.Schema) {
		// The reflector shares its boolean schemas across concurrent
		// derivations. These leaves have no owned definitions to rewrite.
		if node == nil || node == reflection.FalseSchema || node == reflection.TrueSchema {
			return
		}
		if _, seen := visited[node]; seen {
			return
		}
		visited[node] = struct{}{}
		nodes = append(nodes, node)
		if name, local := strings.CutPrefix(node.Ref, definitionPrefix); local {
			if _, seen := entered[name]; !seen {
				entered[name] = struct{}{}
				reached = append(reached, name)
				visit(d.definitions[name])
			}
		}
		for _, child := range subschemas(node) {
			visit(child)
		}
	}
	visit(root)
	return nodes, reached
}

func (d *derivation) rootSchema(path []*reflection.Schema) *reflection.Schema {
	var refinements []*reflection.Schema
	for _, shape := range path[:len(path)-1] {
		siblings := *shape
		if shape.Ref != "" {
			siblings.Ref = ""
		} else {
			siblings.AllOf = nil
			if len(shape.AllOf) > 1 {
				siblings.AllOf = slices.Clone(shape.AllOf[1:])
			}
		}
		if !reflect.ValueOf(siblings).IsZero() {
			refinements = append(refinements, &siblings)
		}
	}
	// Tool and provider boundaries require the complete root wire shape.
	// Keep every intermediate owner's refinement without mutating its
	// definition or expanding recursive references in child properties.
	root := *path[len(path)-1]
	root.AllOf = append(slices.Clone(root.AllOf), refinements...)
	return &root
}

func (d *derivation) reflect(typeOf reflect.Type) *reflection.Schema {
	rootType := jsoncodec.IndirectType(typeOf)
	var owned *reflection.Schema
	reflector := reflection.Reflector{
		Anonymous: true,
		Namer:     d.typeName,
		Mapper: func(candidate reflect.Type) *reflection.Schema {
			shape := d.mapType(candidate)
			if candidate == rootType {
				owned = shape
			}
			return shape
		},
	}
	shape := d.collect(reflector.ReflectFromType(typeOf))
	// ReflectFromType copies Mapper's result. Deferred refinements must still
	// reach the owned root; only final publication may copy that representation.
	if owned != nil {
		return owned
	}
	return shape
}

func (d *derivation) collect(shape *reflection.Schema) *reflection.Schema {
	for name, definition := range shape.Definitions {
		d.definitions[name] = definition
	}
	shape.Definitions = nil
	shape.Version = ""
	return shape
}

func (d *derivation) typeName(typeOf reflect.Type) string {
	// Namer sees nested pointer types before the reflector follows them.
	// A pointer-only cycle cannot yield a model or a concrete JSON type.
	if typeOf.Kind() == reflect.Pointer && jsoncodec.IndirectType(typeOf) == nil {
		panic(fmt.Sprintf("%v: pointer cycle without a wire shape", typeOf))
	}
	// The reflector handles this hook before Mapper, which would bypass the
	// domain owner and silently reinstate the replaced modeling contract.
	if typeOf.Implements(reflect.TypeFor[interface{ JSONSchemaAlias() any }]()) {
		panic(fmt.Sprintf("%v: JSONSchemaAlias is unsupported; use JSONSchemaModel", typeOf))
	}
	return d.definitionName(typeOf)
}

// definitionName is the derivation-local identity of a named Go type; an
// unnamed type has none. Publication replaces it with a readable label.
func (d *derivation) definitionName(typeOf reflect.Type) string {
	if typeOf.Name() == "" || typeOf.PkgPath() == "" {
		return ""
	}
	name := typeOf.PkgPath() + "." + typeOf.Name()
	d.sources[name] = typeOf
	return name
}

func (d *derivation) mapType(typeOf reflect.Type) *reflection.Schema {
	requireValueReceiver(typeOf, reflect.TypeFor[Modeler](), "JSONSchemaModel")
	requireValueReceiver(typeOf, reflect.TypeFor[Enumerator](), "JSONSchemaEnum")
	requireValueReceiver(typeOf, reflect.TypeFor[Patterned](), "JSONSchemaPattern")
	requireValueReceiver(typeOf, reflect.TypeFor[Constrained](), "JSONSchemaConstraints")
	if typeOf.Implements(reflect.TypeFor[Modeler]()) {
		return d.model(typeOf)
	}
	if typeOf == reflect.TypeFor[url.URL]() {
		// URL has no JSON codec. Userinfo has no exported fields, so JSON v2
		// can encode User only as null; the remaining fields retain their owner.
		fields := slices.Collect(typeOf.Fields())
		var userinfo string
		for index := range fields {
			switch {
			case fields[index].Type == reflect.TypeFor[*url.Userinfo]():
				fields[index].Type = reflect.TypeFor[any]()
				userinfo = fields[index].Name
			case fields[index].Type.Kind() == reflect.Pointer:
				fields[index].Tag += reflect.StructTag(` jsonschema:"` + nullableSchemaTag + `"`)
			}
		}
		shape := d.reflect(reflect.StructOf(fields))
		shape.Properties.Set(userinfo, &reflection.Schema{Type: schemaTypeNull})
		return shape
	}
	if shape := reflectWireType(typeOf); shape != nil {
		return shape
	}
	if typeOf.Kind() == reflect.Struct && typeOf != reflect.TypeFor[time.Time]() {
		return d.object(typeOf)
	}
	return nil
}

func (d *derivation) model(typeOf reflect.Type) *reflection.Schema {
	return d.project(typeOf, func() *reflection.Schema {
		model := reflect.Zero(typeOf).Interface().(Modeler).JSONSchemaModel()
		if lo.IsNil(model) {
			panic(fmt.Sprintf("%v.JSONSchemaModel returned nil", typeOf))
		}
		modelType := reflect.TypeOf(model)
		if modelType.Kind() == reflect.Pointer {
			// A pointer model encodes nil as null beside its element's wire shape.
			return &reflection.Schema{AnyOf: nullableBranches(d.reflect(modelType.Elem()))}
		}
		return d.reflect(modelType)
	})
}

// The reflector chooses field keywords from the immediate JSON type. A
// model reference has no type of its own. Supply the wire kinds only while
// parsing tags. Only the field's refinements belong beside its reference.
func (d *derivation) modelTagTypes(field *reflection.Schema) bool {
	wire := d.tagShape(field)
	if wire == nil || wire.Type == "" || wire.Type == schemaTypeObject {
		return false
	}
	field.Type = wire.Type
	if wire.Items != nil {
		field.Items = &reflection.Schema{}
		if item := d.tagShape(wire.Items); item != nil {
			field.Items.Type = item.Type
		}
	}
	return true
}

func (d *derivation) tagShape(schema *reflection.Schema) *reflection.Schema {
	shape, err := nonNullShape(schema, d.definitions)
	if err != nil {
		panic(err)
	}
	return shape
}

func (d *derivation) object(typeOf reflect.Type) *reflection.Schema {
	return d.project(typeOf, func() *reflection.Schema {
		projection, err := projectStructFields(typeOf)
		if err != nil {
			panic(err)
		}
		var models []*reflection.Schema
		reflector := reflection.Reflector{
			Anonymous:                  true,
			RequiredFromJSONSchemaTags: true,
			Namer:                      d.typeName,
			Mapper: func(candidate reflect.Type) *reflection.Schema {
				if candidate == projection.typeOf {
					return nil
				}
				field := d.mapType(candidate)
				if candidate.Implements(reflect.TypeFor[Modeler]()) && d.modelTagTypes(field) {
					models = append(models, field)
				}
				return field
			},
		}
		shape := d.collect(reflector.ReflectFromType(projection.typeOf))
		for _, field := range models {
			field.Type = ""
			if field.Items != nil {
				field.Items.Type = ""
				if reflect.ValueOf(*field.Items).IsZero() {
					field.Items = nil
				}
			}
		}
		projection.apply(shape)
		return shape
	})
}

// Null may already belong to the element's domain. An exclusive union
// would reject it whenever both branches match.
func nullableBranches(property *reflection.Schema) []*reflection.Schema {
	return []*reflection.Schema{property, {Type: schemaTypeNull}}
}

func nullableProperty(property *reflection.Schema) *reflection.Schema {
	// Field annotations describe the entire nullable property. Keep the original
	// shape in the union so deferred domain constraints still reach their owner.
	nullable := &reflection.Schema{
		AnyOf:       nullableBranches(property),
		Title:       property.Title,
		Description: property.Description,
		Default:     property.Default,
		Deprecated:  property.Deprecated,
		ReadOnly:    property.ReadOnly,
		WriteOnly:   property.WriteOnly,
		Examples:    property.Examples,
		Extras:      property.Extras,
	}
	property.Title, property.Description = "", ""
	property.Default, property.Examples, property.Extras = nil, nil, nil
	property.Deprecated, property.ReadOnly, property.WriteOnly = false, false, false
	return nullable
}

func (d *derivation) project(typeOf reflect.Type, derive func() *reflection.Schema) *reflection.Schema {
	definition, exists := d.projections[typeOf]
	name := d.definitionName(typeOf)
	shared := name != "" || typeOf.Implements(reflect.TypeFor[Modeler]())
	if !shared || !exists {
		definition = &reflection.Schema{}
		d.constraintSources[definition] = []reflect.Type{typeOf}
		if shared {
			d.projections[typeOf] = definition
		}
		if name != "" {
			d.definitions[name] = definition
		}
		wire := derive()
		*definition = *wire
		d.constraintSources[definition] = append(d.constraintSources[definition], d.constraintSources[wire]...)
	}
	if name != "" {
		return &reflection.Schema{Ref: definitionPrefix + name}
	}
	if shared {
		return &reflection.Schema{AllOf: []*reflection.Schema{definition}}
	}
	// Anonymous objects have no reference boundary. Each occurrence must own
	// the schema that the reflector will refine with that field's tags.
	return definition
}

func (d *derivation) applyConstraints() error {
	projections := make(map[*reflection.Schema][]*reflection.Schema)
	for definition, sources := range d.constraintSources {
		for _, source := range sources {
			if err := d.projectConstraints(source, definition, projections); err != nil {
				return err
			}
		}
	}
	// Shape lookup observes only wire definitions, regardless of map order.
	// Refinements become intersections after every property path is validated.
	for definition, refinements := range projections {
		definition.AllOf = append(definition.AllOf, refinements...)
	}
	return nil
}

func (d *derivation) projectConstraints(owner reflect.Type, definition *reflection.Schema, projections map[*reflection.Schema][]*reflection.Schema) error {
	if owner == nil {
		return nil
	}
	value := reflect.Zero(owner).Interface()
	var projection *reflection.Schema
	if constrained, ok := value.(Constrained); ok {
		var err error
		projection, err = constrained.JSONSchemaConstraints().schema(definition, d.definitions)
		if err != nil {
			return fmt.Errorf("constraints for %v: %w", owner, err)
		}
	}
	if owner.Implements(reflect.TypeFor[Modeler]()) {
		if stringSchema := stringConstraint(value); stringSchema != nil {
			if projection == nil {
				projection = &reflection.Schema{}
			}
			projection.AllOf = append(projection.AllOf, stringSchema)
		}
	}
	if projection != nil {
		projections[definition] = append(projections[definition], projection)
	}
	return nil
}

func referencedShape(shape *reflection.Schema, definitions reflection.Definitions) (*reflection.Schema, error) {
	path, err := wireShapePath(shape, definitions)
	if err != nil || len(path) == 0 {
		return nil, err
	}
	return path[len(path)-1], nil
}

// A lone allOf wraps an unnamed Modeler. Capture that path before owned
// refinements are appended, so root publication cannot mistake a constraint
// intersection for the model's wire shape.
func wireShapePath(shape *reflection.Schema, definitions reflection.Definitions) ([]*reflection.Schema, error) {
	var path []*reflection.Schema
	visited := make(map[*reflection.Schema]struct{})
	for shape != nil {
		if _, repeated := visited[shape]; repeated {
			return nil, errors.New("model references a cycle without a wire shape")
		}
		visited[shape] = struct{}{}
		path = append(path, shape)
		if shape.Ref != "" {
			name, local := strings.CutPrefix(shape.Ref, definitionPrefix)
			if !local || definitions[name] == nil {
				return nil, fmt.Errorf("unknown schema definition %q", shape.Ref)
			}
			shape = definitions[name]
			continue
		}
		if shape.Type == "" && shape.Properties == nil && len(shape.AllOf) == 1 {
			shape = shape.AllOf[0]
			continue
		}
		return path, nil
	}
	return path, nil
}

// The concrete branch supplies property names and keyword types. A Modeler
// and the field that uses it can each admit null without losing that branch.
func nonNullShape(shape *reflection.Schema, definitions reflection.Definitions) (*reflection.Schema, error) {
	var seen []*reflection.Schema
	for {
		wire, err := referencedShape(shape, definitions)
		if err != nil || wire == nil || len(wire.AnyOf) != 2 || wire.AnyOf[1].Type != schemaTypeNull {
			return wire, err
		}
		if slices.Contains(seen, wire) {
			return nil, errors.New("nullable model references a cycle without a wire shape")
		}
		seen = append(seen, wire)
		shape = wire.AnyOf[0]
	}
}

func reflectWireType(typeOf reflect.Type) *reflection.Schema {
	if definition, known := standardWireType(typeOf); known {
		return definition
	}
	if textEncoded(typeOf) {
		// A text codec always encodes a JSON string; the type may still own
		// its vocabulary or pattern.
		definition := stringConstraint(reflect.Zero(typeOf).Interface())
		if definition == nil {
			definition = &reflection.Schema{Type: schemaTypeString}
		}
		return constrainedWireType(typeOf, definition)
	}
	stringModel := typeOf.Kind() == reflect.String && (typeOf.Implements(reflect.TypeFor[Enumerator]()) || typeOf.Implements(reflect.TypeFor[Patterned]()))
	if !stringModel && hasJSONEncoding(typeOf) {
		panic(fmt.Sprintf("%v: custom encoding requires JSONSchemaModel", typeOf))
	}
	byteSequence := typeOf.Kind() == reflect.Array || typeOf.Kind() == reflect.Slice
	switch {
	case byteSequence && typeOf.Elem() == reflect.TypeFor[byte]():
		return constrainedWireType(typeOf, byteStringSchema(typeOf))
	case typeOf.Kind() == reflect.Float32 || typeOf.Kind() == reflect.Float64:
		return constrainedWireType(typeOf, floatSchema(typeOf))
	}
	if minimum, maximum, integer := integerBounds(typeOf); integer {
		// The reflector writes field tags onto the outer schema. Keeping machine
		// bounds in an intersection lets tags narrow them without widening the type.
		definition := &reflection.Schema{Type: schemaTypeInteger, AllOf: []*reflection.Schema{{Minimum: json.Number(minimum), Maximum: json.Number(maximum)}}}
		return constrainedWireType(typeOf, definition)
	}
	return scalarWireType(typeOf)
}

// standardWireType decides the standard-library and package types reflection
// must not treat as ordinary values; a nil schema leaves one to the reflector.
func standardWireType(typeOf reflect.Type) (*reflection.Schema, bool) {
	switch typeOf {
	case reflect.TypeFor[json.RawMessage](), reflect.TypeFor[time.Time]():
		return nil, true
	case reflect.TypeFor[net.IP]():
		return &reflection.Schema{Type: schemaTypeString, OneOf: []*reflection.Schema{
			{Format: ipv4Format},
			{Format: ipv6Format},
			{Enum: []any{""}},
		}}, true
	case reflect.TypeFor[time.Duration]():
		panic("time.Duration has no default encoding/json/v2 representation; use an explicit wire model and codec")
	case reflect.TypeFor[json.Number]():
		return &reflection.Schema{Type: schemaTypeNumber}, true
	case reflect.TypeFor[Schema]():
		return &reflection.Schema{OneOf: []*reflection.Schema{
			{Type: schemaTypeBoolean},
			{Type: schemaTypeObject},
		}}, true
	default:
		return nil, false
	}
}

func integerBounds(typeOf reflect.Type) (minimum, maximum string, integer bool) {
	switch typeOf.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		bound := int64(^uint64(0) >> (65 - typeOf.Bits()))
		return strconv.FormatInt(-bound-1, 10), strconv.FormatInt(bound, 10), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "0", strconv.FormatUint(^uint64(0)>>(64-typeOf.Bits()), 10), true
	default:
		return "", "", false
	}
}

// scalarWireType leaves an unconstrained type to the reflector and requires a
// constrained non-struct type to be a string-like scalar.
func scalarWireType(typeOf reflect.Type) *reflection.Schema {
	value := reflect.Zero(typeOf).Interface()
	if _, ok := value.(Constrained); !ok || typeOf.Kind() == reflect.Struct {
		return stringConstraint(value)
	}
	definition := stringConstraint(value)
	if definition == nil {
		if typeOf.Kind() != reflect.String {
			panic("constraints require a supported scalar or struct")
		}
		definition = &reflection.Schema{Type: schemaTypeString}
	}
	return constrainedWireType(typeOf, definition)
}

func constrainedWireType(typeOf reflect.Type, definition *reflection.Schema) *reflection.Schema {
	if owner, ok := reflect.Zero(typeOf).Interface().(Constrained); ok {
		constraint, err := owner.JSONSchemaConstraints().schema(nil, nil)
		if err != nil {
			panic(err)
		}
		definition.AllOf = append(definition.AllOf, constraint)
	}
	return definition
}

// contentEncoding is only an annotation. The format enforces the codec for
// every length, and arrays also constrain the decoded byte count.
func byteStringSchema(typeOf reflect.Type) *reflection.Schema {
	const (
		alphabet = "[A-Za-z0-9+/]"
		quantum  = 3
	)
	definition := &reflection.Schema{Type: schemaTypeString, ContentEncoding: Base64Format, Format: Base64Format}
	if typeOf.Kind() == reflect.Array {
		length := uint64(base64.StdEncoding.EncodedLen(typeOf.Len()))
		padding := (quantum - typeOf.Len()%quantum) % quantum
		definition.AllOf = []*reflection.Schema{{
			MinLength: &length, MaxLength: &length,
			Pattern: "^" + alphabet + "*" + strings.Repeat("=", padding) + "$",
		}}
	}
	return definition
}

func floatSchema(typeOf reflect.Type) *reflection.Schema {
	if typeOf.Kind() == reflect.Float64 {
		// Schema numbers also cross SDKs that decode through float64. Its
		// overflow midpoint cannot be carried by those transports.
		bound := new(big.Rat).SetFloat64(math.MaxFloat64).FloatString(0)
		return &reflection.Schema{Type: schemaTypeNumber, AllOf: []*reflection.Schema{{
			Minimum: json.Number("-" + bound), Maximum: json.Number(bound),
		}}}
	}
	// JSON decoding rounds to the nearest float. The midpoint above the last
	// finite value overflows; using MaxFloat itself would reject its rounded JSON
	// encoding, notably float32's 3.4028235e38. Both midpoints are exact integers.
	limit := new(big.Rat).SetFloat64(math.MaxFloat32)
	previous := float64(math.Nextafter32(math.MaxFloat32, 0))
	halfStep := new(big.Rat).SetFloat64(math.MaxFloat32 - previous)
	halfStep.Quo(halfStep, big.NewRat(2, 1))
	limit.Add(limit, halfStep)
	bound := limit.FloatString(0)
	return &reflection.Schema{Type: schemaTypeNumber, AllOf: []*reflection.Schema{{
		ExclusiveMinimum: json.Number("-" + bound),
		ExclusiveMaximum: json.Number(bound),
	}}}
}

func hasCustomEncoding(typeOf reflect.Type) bool {
	return hasJSONEncoding(typeOf) || implementsEither(typeOf, reflect.TypeFor[encoding.TextMarshaler]())
}

func hasJSONEncoding(typeOf reflect.Type) bool {
	return implementsEither(typeOf, reflect.TypeFor[json.Marshaler]()) || implementsEither(typeOf, reflect.TypeFor[jsonv2.MarshalerTo]())
}

// textEncoded reports a type that JSON v2 encodes through MarshalText: a JSON
// codec on the same type takes precedence over its text codec.
func textEncoded(typeOf reflect.Type) bool {
	return implementsEither(typeOf, reflect.TypeFor[encoding.TextMarshaler]()) && !hasJSONEncoding(typeOf)
}

func implementsEither(typeOf, iface reflect.Type) bool {
	return typeOf.Implements(iface) || reflect.PointerTo(typeOf).Implements(iface)
}

func requireValueReceiver(typeOf, iface reflect.Type, method string) {
	if !typeOf.Implements(iface) && reflect.PointerTo(typeOf).Implements(iface) {
		panic(fmt.Sprintf("%v.%s requires a value receiver", typeOf, method))
	}
}

// stringConstraint derives the vocabulary a named string type owns. Enum and
// pattern live in an intersection so field tags written onto the outer schema can
// only narrow the owned set, never widen or replace it, mirroring integer bounds.
// A type that owns both an enum and a pattern contributes both; neither is dropped.
func stringConstraint(value any) *reflection.Schema {
	var owned []*reflection.Schema
	if enumerator, ok := value.(Enumerator); ok {
		members := enumerator.JSONSchemaEnum()
		enum := make([]any, len(members))
		for index, member := range members {
			enum[index] = member
		}
		owned = append(owned, &reflection.Schema{Enum: enum})
	}
	if patterned, ok := value.(Patterned); ok {
		owned = append(owned, &reflection.Schema{Pattern: patterned.JSONSchemaPattern()})
	}
	if owned == nil {
		return nil
	}
	return &reflection.Schema{Type: schemaTypeString, AllOf: owned}
}
