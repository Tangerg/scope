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
// Steps run, because replay depends on them. A Dispatcher allows external
// Effects. Replacing its implementation preserves the binding contract.
type BindingConfig struct {
	Definition Definition
	// Children lists this parent's static programs. Bind freezes the set
	// and rejects independent bindings for one ProgramRef with ErrInvalidProgram.
	// Copies and calls to Erase share a binding. Order and repeated uses of
	// the same binding do not affect the set's digest.
	Children      []Program[Payload, Payload]
	Dispatcher    Dispatcher
	Revision      string
	Configuration any
}

// Program is a typed view of one immutable binding. Each call to Bind creates
// a distinct binding, even when the declarations yield the same ProgramRef.
// The zero value is unbound.
type Program[I, O any] struct {
	// Preserve the port types and leave equality to ProgramRef.
	_ [0]func(I) O
	*binding
}

type binding struct {
	reference  ProgramRef
	descriptor Descriptor
	definition Definition
	dispatcher Dispatcher
	children   childBindings
}

var (
	emptyChildDigest        = lo.Must(childBindings(nil).digest())
	nullConfigurationDigest = lo.Must(configurationDigest(nil))
)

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
	children, childDigest, err := bindChildren(compiler.build, config.Children)
	if err != nil {
		return Program[I, O]{}, err
	}
	configuration := nullConfigurationDigest
	if config.Configuration != nil {
		configuration, err = configurationDigest(config.Configuration)
		if err != nil {
			return Program[I, O]{}, fmt.Errorf("%w: configuration: %w", ErrInvalidProgram, err)
		}
	}
	reference, err := newProgramRef(programIdentityWire{
		Name: descriptor.Name(), Build: compiler.build, Contract: descriptor.Digest(),
		Configuration: configuration, Revision: config.Revision, Children: childDigest, Dispatch: config.Dispatcher != nil,
	})
	if err != nil {
		return Program[I, O]{}, fmt.Errorf("%w: %w", ErrInvalidProgram, err)
	}
	return Program[I, O]{binding: &binding{
		reference:  reference,
		descriptor: descriptor,
		definition: config.Definition,
		dispatcher: config.Dispatcher,
		children:   children,
	}}, nil
}

func configurationDigest(value any) (Digest, error) {
	payload, err := EncodePayload(value)
	if err != nil {
		return Digest{}, err
	}
	return payload.digest(), nil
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

func (p Program[I, O]) ProgramRef() ProgramRef {
	if !p.Valid() {
		return ProgramRef{}
	}
	return p.reference
}

func (p Program[I, O]) Descriptor() Descriptor {
	if !p.Valid() {
		return Descriptor{}
	}
	return p.descriptor
}

func (p Program[I, O]) Definition() Definition {
	if !p.Valid() {
		return nil
	}
	return p.definition
}

// Valid reports whether Bind admitted this program.
func (p Program[I, O]) Valid() bool {
	return p.binding != nil
}

// childBindings is immutable and strictly ordered by the digest derived by
// newProgramRef. Each search key names one binding within this parent.
type childBindings []*binding

func bindChildren(build string, declared []Program[Payload, Payload]) (childBindings, Digest, error) {
	if len(declared) == 0 {
		return nil, emptyChildDigest, nil
	}
	children := make(childBindings, len(declared))
	for i, child := range declared {
		if !child.Valid() {
			return nil, Digest{}, fmt.Errorf("%w: child binding is invalid", ErrInvalidProgram)
		}
		if child.reference.Build() != build {
			return nil, Digest{}, fmt.Errorf("%w: child build differs from compiler build", ErrInvalidProgram)
		}
		children[i] = child.binding
	}
	compare := func(left, right *binding) int {
		return left.compareDigest(right.reference.Digest())
	}
	slices.SortFunc(children, compare)
	// Compact only repeated uses of the same binding. Equal declarations
	// can carry different dispatchers, which are absent from ProgramRef.
	children = slices.Compact(children)
	for i := 1; i < len(children); i++ {
		if compare(children[i-1], children[i]) == 0 {
			return nil, Digest{}, fmt.Errorf("%w: multiple bindings for child program %q", ErrInvalidProgram, children[i].reference.Name())
		}
	}
	// Compact clears duplicates but retains a slot per call site for the
	// lifetime of the parent. Keep storage proportional to the binding set.
	if len(children) < len(declared) {
		children = slices.Clone(children)
	}
	digest, err := children.digest()
	if err != nil {
		return nil, Digest{}, fmt.Errorf("%w: bindings digest: %w", ErrInvalidProgram, err)
	}
	return children, digest, nil
}

func (b *binding) compareDigest(digest Digest) int {
	return strings.Compare(b.reference.Digest().String(), digest.String())
}

func (c childBindings) lookup(digest Digest) (Program[Payload, Payload], bool) {
	i, found := slices.BinarySearchFunc(c, digest, (*binding).compareDigest)
	if !found {
		return Program[Payload, Payload]{}, false
	}
	return Program[Payload, Payload]{binding: c[i]}, true
}

func (c childBindings) digest() (Digest, error) {
	references := make([]*programIdentityWire, len(c))
	for i, child := range c {
		references[i] = &child.reference.declaration
	}
	return digestJSON(references)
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
