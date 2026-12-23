package run

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/jsonschema"
)

var ErrInvalidProgram = errors.New("run: invalid program")

// BindingConfig declares a Program. The [ProgramRef] depends on the Descriptor,
// the JSON of Configuration, Revision, and Children, and on whether there are a
// Dispatcher and a TerminationGrace, but not on which. Revision names the
// callbacks Steps run; see [github.com/Tangerg/scope/agent].
type BindingConfig struct {
	Definition Definition
	// Children are the Programs this one can start, in any order. Two Programs
	// bound separately with the same ProgramRef are an error, so bind a shared
	// child once.
	Children      []Program[Payload, Payload]
	Dispatcher    Dispatcher
	Revision      string
	Configuration any
	// TerminationGrace is how long the process may clean up before a
	// cancellation or a deadline ends it. Its next [Turn] carries the
	// Termination, and its dispatches in flight are canceled. After recovery it
	// has the whole time again. Without a grace, before the first committed
	// Step, or after [Handle.Kill], the process ends at once.
	TerminationGrace time.Duration
}

// Build identifies the code a Host runs. A Program starts and recovers only on
// a Runtime of the Build that bound it.
type Build string

func (b Build) Valid() bool { return ValidDescription(string(b)) }

// Bind returns the Program config declares, with input I and output O. Their
// schemas must equal those of the Descriptor; a [Payload] fits any schema.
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
	if config.TerminationGrace < 0 {
		return nil, errors.New("termination grace must not be negative")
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
		Graceful: config.TerminationGrace > 0,
	})
	if err != nil {
		return nil, err
	}
	return &binding{
		reference:  reference,
		descriptor: descriptor,
		definition: config.Definition,
		dispatcher: config.Dispatcher,
		grace:      config.TerminationGrace,
		children:   children,
	}, nil
}

func (b Build) bindChildren(declared []Program[Payload, Payload]) (childPrograms, error) {
	children := make(childPrograms)
	for _, child := range declared {
		if !child.Valid() {
			return nil, errors.New("child program is unbound")
		}
		if child.reference.Build() != b {
			return nil, fmt.Errorf("child program %q was bound by build %q", child.reference.Name(), child.reference.Build())
		}
		digest := child.reference.Digest()
		if bound, found := children[digest]; found && bound != child.binding {
			return nil, fmt.Errorf("child program %q has more than one binding", child.reference.Name())
		}
		children[digest] = child.binding
	}
	return children, nil
}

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

// Program is a Definition bound to a Build, with input I and output O. It is
// immutable. The zero value is unbound.
type Program[I, O any] struct {
	_ [0]func(I) O
	*binding
}

type binding struct {
	reference  ProgramRef
	descriptor Descriptor
	definition Definition
	dispatcher Dispatcher
	grace      time.Duration
	children   childPrograms
}

// Erase returns the same Program with [Payload] as its input and output.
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

func (p Program[I, O]) Valid() bool {
	return p.binding != nil
}

type childPrograms map[Digest]*binding

func (b *binding) resolveChild(reference ProgramRef, resolver ProgramResolver) (Program[Payload, Payload], error) {
	if reference == b.reference {
		return Program[Payload, Payload]{binding: b}, nil
	}
	if child, found := b.children[reference.Digest()]; found {
		return Program[Payload, Payload]{binding: child}, nil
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

func (c childPrograms) digest() (Digest, error) {
	digests := slices.SortedFunc(maps.Keys(c), func(a, b Digest) int { return strings.Compare(a.String(), b.String()) })
	declarations := make([]*programDeclaration, len(digests))
	for i, digest := range digests {
		declarations[i] = &c[digest].reference.declaration
	}
	return digestJSON(declarations)
}
