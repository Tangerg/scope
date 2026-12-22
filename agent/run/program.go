package run

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/jsonschema"
)

var ErrInvalidProgram = errors.New("run: invalid program")

// BindingConfig declares one Program. [Build.Bind] freezes its canonical JSON,
// including Configuration. Revision must identify the opaque callbacks the Definition's
// Steps run, because replay depends on them. A Dispatcher allows external
// Effects. Replacing its implementation preserves the binding contract.
type BindingConfig struct {
	Definition Definition
	// Children lists this parent's static programs. Binding freezes the set
	// and rejects independent bindings for one ProgramRef with ErrInvalidProgram.
	// Copies and calls to Erase share a binding. Order and repeated uses of
	// the same binding do not affect the set's digest.
	Children      []Program[Payload, Payload]
	Dispatcher    Dispatcher
	Revision      string
	Configuration any
}

// Build identifies the code a Host runs. A Program starts and recovers only on
// a Runtime of the Build that bound it.
type Build string

func (b Build) Valid() bool { return ValidDescription(string(b)) }

// Bind freezes config into a Program whose input and output ports are I and O.
// Payload accepts any port schema.
func (b Build) Bind[I, O any](config BindingConfig) (Program[I, O], error) {
	bound, err := b.bind(config)
	if err != nil {
		return Program[I, O]{}, fmt.Errorf("%w: %w", ErrInvalidProgram, err)
	}
	if err := checkPort[I](bound.descriptor.InputSchema()); err != nil {
		return Program[I, O]{}, fmt.Errorf("%w: input: %w", ErrInvalidProgram, err)
	}
	if err := checkPort[O](bound.descriptor.OutputSchema()); err != nil {
		return Program[I, O]{}, fmt.Errorf("%w: output: %w", ErrInvalidProgram, err)
	}
	return Program[I, O]{binding: bound}, nil
}

func (b Build) bind(config BindingConfig) (*binding, error) {
	if !b.Valid() {
		return nil, errors.New("build is invalid")
	}
	if lo.IsNil(config.Definition) {
		return nil, errors.New("definition is required")
	}
	if config.Dispatcher != nil && lo.IsNil(config.Dispatcher) {
		return nil, errors.New("dispatcher is typed nil")
	}
	descriptor, err := invokeCallback("Definition.Descriptor", func() (Descriptor, error) {
		return config.Definition.Descriptor(), nil
	})
	if err != nil {
		return nil, err
	}
	children, err := b.bindChildren(config.Children)
	if err != nil {
		return nil, err
	}
	childDigest, err := children.digest()
	if err != nil {
		return nil, fmt.Errorf("children: %w", err)
	}
	configuration, err := EncodePayload(config.Configuration)
	if err != nil {
		return nil, fmt.Errorf("configuration: %w", err)
	}
	reference, err := newProgramRef(programDeclaration{
		Name: descriptor.Name(), Build: b, Contract: descriptor.Digest(),
		Configuration: configuration.digest(), Revision: config.Revision, Children: childDigest, Dispatch: config.Dispatcher != nil,
	})
	if err != nil {
		return nil, err
	}
	return &binding{
		reference:  reference,
		descriptor: descriptor,
		definition: config.Definition,
		dispatcher: config.Dispatcher,
		children:   children,
	}, nil
}

func (b Build) bindChildren(declared []Program[Payload, Payload]) (childPrograms, error) {
	children := make(childPrograms, len(declared))
	for i, child := range declared {
		if !child.Valid() {
			return nil, errors.New("child program is unbound")
		}
		if child.reference.Build() != b {
			return nil, fmt.Errorf("child program %q was bound by build %q", child.reference.Name(), child.reference.Build())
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
			return nil, fmt.Errorf("child program %q has more than one binding", children[i].reference.Name())
		}
	}
	// Compact clears duplicates but retains a slot per call site for the
	// lifetime of the parent. Keep storage proportional to the binding set.
	if len(children) < len(declared) {
		children = slices.Clone(children)
	}
	return children, nil
}

// checkPort reports how T's schema differs from the one its port declares.
func checkPort[T any](declared jsonschema.Schema) error {
	if reflect.TypeFor[T]() == reflect.TypeFor[Payload]() {
		return nil
	}
	schema, err := jsonschema.For[T]()
	if err != nil {
		return err
	}
	if !schema.Equal(declared) {
		return fmt.Errorf("type %v does not match the declared schema", reflect.TypeFor[T]())
	}
	return nil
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
	children   childPrograms
}

// Erase preserves the same frozen binding for heterogeneous child graphs.
func (p Program[I, O]) Erase() Program[Payload, Payload] {
	return Program[Payload, Payload]{binding: p.binding}
}

func (p Program[I, O]) Ref() ProgramRef {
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

// Valid reports whether a Build bound this program.
func (p Program[I, O]) Valid() bool {
	return p.binding != nil
}

// childPrograms is immutable and strictly ordered by the digest derived by
// newProgramRef. Each search key names one binding within this parent.
type childPrograms []*binding

// resolveChild finds the program a child of b runs: b itself, one of its static
// children, or what the Host's resolver supplies for reference.
func (b *binding) resolveChild(reference ProgramRef, resolver ProgramResolver) (Program[Payload, Payload], error) {
	if reference == b.reference {
		return Program[Payload, Payload]{binding: b}, nil
	}
	if child, found := b.children.lookup(reference.Digest()); found {
		return child, nil
	}
	if resolver == nil {
		return Program[Payload, Payload]{}, fmt.Errorf("%w: child %q is undeclared and the Runtime has no ProgramResolver", ErrInvalidProgram, reference.Name())
	}
	program, err := invokeCallback("ProgramResolver.Resolve", func() (Program[Payload, Payload], error) { return resolver.Resolve(reference) })
	if err != nil {
		return Program[Payload, Payload]{}, err
	}
	if program.Ref() != reference {
		return Program[Payload, Payload]{}, fmt.Errorf("%w: the ProgramResolver returned %s for %s", ErrInvalidProgram, program.Ref(), reference)
	}
	return program, nil
}

func (b *binding) compareDigest(digest Digest) int {
	return strings.Compare(b.reference.Digest().String(), digest.String())
}

func (c childPrograms) lookup(digest Digest) (Program[Payload, Payload], bool) {
	i, found := slices.BinarySearchFunc(c, digest, (*binding).compareDigest)
	if !found {
		return Program[Payload, Payload]{}, false
	}
	return Program[Payload, Payload]{binding: c[i]}, true
}

func (c childPrograms) digest() (Digest, error) {
	references := make([]*programDeclaration, len(c))
	for i, child := range c {
		references[i] = &child.reference.declaration
	}
	return digestJSON(references)
}
