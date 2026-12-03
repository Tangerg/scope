package run

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/Tangerg/scope/jsonschema"

	"github.com/samber/lo"
)

var ErrInvalidProgram = errors.New("run: invalid program")

// BindingConfig declares one Program. Bind freezes its canonical JSON, including
// Configuration. Revision must identify the opaque callbacks the Definition's
// Steps run, because replay depends on them; the Dispatcher and other
// Effect-side collaborators do not affect replay.
type BindingConfig struct {
	Definition Definition
	// Children are the static programs this binding can resolve without a resolver.
	// Bind copies the set; its order and repeated references do not affect identity.
	Children      []Program[Payload, Payload]
	Dispatcher    Dispatcher
	Revision      string
	Configuration any
}

// Program is an immutable binding of one Definition, its optional external
// Dispatcher, and an exact value reference used by Process logs.
type Program[I, O any] struct {
	_ [0]*func(I) O
	binding
}

type binding struct {
	reference  ProgramRef
	descriptor Descriptor
	definition Definition
	dispatcher Dispatcher
	// children are the canonical static child bindings, ordered by
	// reference digest. Their references make up reference's bindings digest.
	children []Program[Payload, Payload]
}

func Bind[I, O any](compiler *Compiler, config BindingConfig) (Program[I, O], error) {
	if compiler == nil || compiler.build == "" {
		return Program[I, O]{}, ErrInvalidProgram
	}
	if lo.IsNil(config.Definition) {
		return Program[I, O]{}, fmt.Errorf("%w: definition is required", ErrInvalidProgram)
	}
	if config.Dispatcher != nil && lo.IsNil(config.Dispatcher) {
		return Program[I, O]{}, fmt.Errorf("%w: dispatcher is typed nil", ErrInvalidProgram)
	}
	descriptor, err := definitionDescriptor(config.Definition)
	if err != nil {
		return Program[I, O]{}, err
	}
	if operationErr := matchesPort[I](descriptor.InputSchema()); operationErr != nil {
		return Program[I, O]{}, fmt.Errorf("%w: input: %w", ErrInvalidProgram, operationErr)
	}
	if operationErr := matchesPort[O](descriptor.OutputSchema()); operationErr != nil {
		return Program[I, O]{}, fmt.Errorf("%w: output: %w", ErrInvalidProgram, operationErr)
	}
	children, bindings, err := bindChildren(compiler.build, config.Children)
	if err != nil {
		return Program[I, O]{}, err
	}
	configuration, err := EncodePayload(config.Configuration)
	if err != nil {
		return Program[I, O]{}, fmt.Errorf("%w: configuration: %w", ErrInvalidProgram, err)
	}
	reference, err := newProgramRef(programIdentityWire{
		Name: descriptor.Name(), Build: compiler.build, Contract: descriptor.Digest(),
		Configuration: ComputeDigest(configuration.data), Revision: config.Revision, Children: bindings,
	})
	if err != nil {
		return Program[I, O]{}, fmt.Errorf("%w: %w", ErrInvalidProgram, err)
	}
	return Program[I, O]{binding: binding{
		reference:  reference,
		descriptor: descriptor,
		definition: config.Definition,
		dispatcher: config.Dispatcher,
		children:   children,
	}}, nil
}

// Erase preserves the same frozen binding for heterogeneous child graphs.
func (p Program[I, O]) Erase() Program[Payload, Payload] {
	return Program[Payload, Payload]{binding: p.binding}
}

func matchesPort[T any](schema jsonschema.Schema) error {
	if reflect.TypeFor[T]() == reflect.TypeFor[Payload]() {
		return nil
	}
	actual, err := jsonschema.For[T]()
	if err != nil {
		return err
	}
	if !actual.Equal(schema) {
		return fmt.Errorf("type %v does not match the declared schema", reflect.TypeFor[T]())
	}
	return nil
}

func (p Program[I, O]) ProgramRef() ProgramRef { return p.reference }

func (p Program[I, O]) Descriptor() Descriptor { return p.descriptor }

func (p Program[I, O]) Definition() Definition { return p.definition }

func (p Program[I, O]) boundChild(reference ProgramRef) (Program[Payload, Payload], bool) {
	index, found := slices.BinarySearchFunc(p.children, reference, compareBoundChild)
	if !found {
		return Program[Payload, Payload]{}, false
	}
	return p.children[index], true
}

// Valid reports whether Bind admitted this program.
func (p Program[I, O]) Valid() bool {
	return p.reference.Valid()
}

func bindChildren(build string, declared []Program[Payload, Payload]) ([]Program[Payload, Payload], Digest, error) {
	children := slices.Clone(declared)
	for _, child := range children {
		if !child.Valid() {
			return nil, Digest{}, fmt.Errorf("%w: child binding is invalid", ErrInvalidProgram)
		}
		if child.ProgramRef().Build() != build {
			return nil, Digest{}, fmt.Errorf("%w: child build differs from compiler build", ErrInvalidProgram)
		}
	}
	slices.SortFunc(children, func(left, right Program[Payload, Payload]) int {
		return compareBoundChild(left, right.reference)
	})
	children = slices.CompactFunc(children, func(left, right Program[Payload, Payload]) bool { return left.reference == right.reference })
	references := make([]ProgramRef, len(children))
	for index, child := range children {
		references[index] = child.reference
	}
	bindings, err := childBindingsDigest(references)
	if err != nil {
		return nil, Digest{}, fmt.Errorf("%w: bindings digest: %w", ErrInvalidProgram, err)
	}
	return children, bindings, nil
}

// compareBoundChild orders static bindings by reference digest, so equal
// binding sets always produce the same bindings digest.
func compareBoundChild(child Program[Payload, Payload], reference ProgramRef) int {
	return strings.Compare(child.reference.digest.String(), reference.digest.String())
}

func definitionDescriptor(definition Definition) (Descriptor, error) {
	descriptor, err := invokeCallback("Definition.Descriptor", func() (Descriptor, error) {
		return definition.Descriptor(), nil
	})
	if err != nil {
		return Descriptor{}, fmt.Errorf("%w: %w", ErrInvalidProgram, err)
	}
	return descriptor, nil
}
