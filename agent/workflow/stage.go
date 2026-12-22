package workflow

import (
	"context"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/enum"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

type StageKind string

const (
	StageKindInvalid   StageKind = ""
	StageKindTransform StageKind = "transform"
	StageKindCall      StageKind = "call"
	StageKindSwitch    StageKind = "switch"
	StageKindFork      StageKind = "fork"
	StageKindMap       StageKind = "map"
	StageKindLoop      StageKind = "loop"
)

func (s StageKind) Valid() bool {
	switch s {
	case StageKindTransform, StageKindCall, StageKindSwitch, StageKindFork, StageKindMap, StageKindLoop:
		return true
	default:
		return false
	}
}

func (s StageKind) String() string { return enum.String(s) }

// Stage is one immutable operation of a Workflow. Every kind is the same
// operation: open a batch of children on the current value, then finish their
// outputs into the next one. Only this package constructs a Stage, which keeps
// the execution algebra closed.
type Stage struct {
	// shape owns what the Stage declares about itself. Its Bindings stay empty,
	// because children owns them.
	shape    StageTopology
	children []Branch
	// callbacks marks opaque Host code, whose identity a Program's Revision must
	// cover.
	callbacks bool
	// retainsInput marks a batch that reads the input after its first Step, to
	// start a later member or to finish. Other Stages leave it to their child.
	retainsInput bool
	// begin places a Stage that has more than one place to start. Nil is the
	// zero cursor.
	begin func(input run.Payload) (cursor, error)
	open  func(at cursor, input run.Payload) (batch, error)
}

// cursor is where within its Stage an execution stands: the Branch a Switch
// selected, or the Iteration a Loop runs, counted from one.
type cursor struct {
	Branch    string `json:"branch,omitempty"`
	Iteration uint64 `json:"iteration,omitzero"`
}

// batch is the children one visit to a Stage runs, and what their outputs in
// member order become.
type batch struct {
	members []member
	// parallel bounds the members running at once.
	parallel int
	finish   func(ctx context.Context, outputs []run.Payload) (outcome, error)
}

// member is one child of a batch. Its id is unique among all the members its
// Stage ever opens, so it names the child across restoration.
type member struct {
	id    string
	child *run.ChildBinding
	input run.Payload
}

// outcome hands value to the next Stage, or to this one at again.
type outcome struct {
	value run.Payload
	again *cursor
}

func lone(child member, finish func(run.Payload) (outcome, error)) batch {
	return batch{
		members: []member{child}, parallel: 1,
		finish: func(_ context.Context, outputs []run.Payload) (outcome, error) { return finish(outputs[0]) },
	}
}

func forward(output run.Payload) (outcome, error) { return outcome{value: output}, nil }

func (s Stage) Valid() bool { return s.open != nil }

// visit opens the batch the Stage runs at one cursor.
func (s Stage) visit(at cursor, input run.Payload) (batch, error) {
	if s.begin == nil && at != (cursor{}) {
		return batch{}, fmt.Errorf("%w: a %s Stage has one place to start", ErrInvalidExecutionState, s.shape.Kind)
	}
	return s.open(at, input)
}

func (s Stage) childKey(child member) (run.ChildKey, error) {
	return run.DeriveChildKey("workflow.child", s.shape.ID, child.id)
}

func (s Stage) topology() StageTopology {
	projected := s.shape
	if s.shape.MaxIterations != nil {
		projected.MaxIterations = new(*s.shape.MaxIterations)
	}
	for _, child := range s.children {
		projected.Bindings = append(projected.Bindings, child.topology())
	}
	return projected
}

// TransformFunc is a bounded, deterministic, side-effect-free reduction. It
// runs inside the Step and is replayed on recovery, so it takes no context.
// External work, and computation long enough to need cancellation, belongs in
// a Call stage, whose child Process does it once as a recorded Effect.
type TransformFunc[I, O any] func(input I) (O, error)

// Transform constructs one typed pure Stage, which runs no child.
func Transform[I, O any](id string, transform TransformFunc[I, O]) (Stage, error) {
	if !run.QualifiedName(id).Valid() || transform == nil {
		return Stage{}, fmt.Errorf("%w: transform %q requires a qualified ID and a function", ErrInvalidStage, id)
	}
	input, inputErr := jsonschema.For[I]()
	output, outputErr := jsonschema.For[O]()
	if err := errors.Join(inputErr, outputErr); err != nil {
		return Stage{}, fmt.Errorf("%w: transform %q schemas: %w", ErrInvalidStage, id, err)
	}
	return Stage{
		shape:     StageTopology{ID: id, Kind: StageKindTransform, InputSchema: input, OutputSchema: output},
		callbacks: true,
		open: func(_ cursor, encoded run.Payload) (batch, error) {
			return batch{finish: func(context.Context, []run.Payload) (outcome, error) {
				value, err := encoded.Decode[I]()
				if err != nil {
					return outcome{}, err
				}
				transformed, err := transform(value)
				if err != nil {
					return outcome{}, err
				}
				return conclude(output, transformed)
			}}, nil
		},
	}, nil
}

// conclude encodes what a callback returned and holds it to the schema derived
// for its type, which a custom codec can still produce outside of.
func conclude[T any](schema jsonschema.Schema, value T) (outcome, error) {
	payload, err := run.EncodePayload(value)
	if err != nil {
		return outcome{}, fmt.Errorf("output: %w", err)
	}
	payload, err = payload.CheckedAgainst(schema)
	if err != nil {
		return outcome{}, fmt.Errorf("output contract: %w", err)
	}
	return outcome{value: payload}, nil
}

// Call constructs the Stage that runs child on the current value.
func Call(id string, child run.ChildBinding) (Stage, error) {
	if !run.QualifiedName(id).Valid() || !child.Valid() {
		return Stage{}, fmt.Errorf("%w: call %q requires a qualified ID and a bound child", ErrInvalidStage, id)
	}
	descriptor := child.Program.Descriptor()
	return Stage{
		shape:    StageTopology{ID: id, Kind: StageKindCall, InputSchema: descriptor.InputSchema(), OutputSchema: descriptor.OutputSchema()},
		children: []Branch{{Child: child}},
		open: func(_ cursor, input run.Payload) (batch, error) {
			return lone(member{child: &child, input: input}, forward), nil
		},
	}, nil
}
