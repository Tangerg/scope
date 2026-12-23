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
	StageKindAttempt   StageKind = "attempt"
	StageKindSwitch    StageKind = "switch"
	StageKindFirst     StageKind = "first"
	StageKindFork      StageKind = "fork"
	StageKindMap       StageKind = "map"
	StageKindLoop      StageKind = "loop"
)

func (s StageKind) Valid() bool {
	switch s {
	case StageKindTransform, StageKindCall, StageKindAttempt, StageKindSwitch, StageKindFirst, StageKindFork, StageKindMap, StageKindLoop:
		return true
	default:
		return false
	}
}

func (s StageKind) String() string { return enum.String(s) }

// Stage is one immutable operation of a Workflow. Every kind is the same
// operation: open a batch of children on the current value, then finish what
// came of them into the next one. Only this package constructs a Stage, which
// keeps the execution algebra closed.
type Stage struct {
	shape        StageTopology
	children     []Branch
	runsHostCode bool
	retainsInput bool
	begin        func(input run.Payload) (cursor, error)
	open         func(at cursor, input run.Payload) (batch, error)
}

type cursor struct {
	Branch    string `json:"branch,omitempty"`
	Iteration uint64 `json:"iteration,omitzero"`
}

type batch struct {
	members        []member
	maxConcurrency int
	need           need
	finish         finishFunc
}

type need uint8

const (
	needEveryOutput need = iota
	needFirstOutput
	needAnswer
)

type finishFunc func(ctx context.Context, results []AttemptResult[run.Payload]) (outcome, error)

type member struct {
	id    string
	child *run.ChildBinding
	input run.Payload
}

type outcome struct {
	value    run.Payload
	repeatAt *cursor
}

func lone(child member, finish func(run.Payload) (outcome, error)) batch {
	return batch{members: []member{child}, maxConcurrency: 1, finish: onOutput(finish)}
}

func onOutput(finish func(run.Payload) (outcome, error)) finishFunc {
	return func(_ context.Context, results []AttemptResult[run.Payload]) (outcome, error) {
		output, _ := results[0].Termination.Output()
		return finish(output)
	}
}

func forward(output run.Payload) (outcome, error) { return outcome{value: output}, nil }

func (s Stage) Valid() bool { return s.open != nil }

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
		shape:        StageTopology{ID: id, Kind: StageKindTransform, InputSchema: input, OutputSchema: output},
		runsHostCode: true,
		open: func(_ cursor, encoded run.Payload) (batch, error) {
			return batch{finish: func(context.Context, []AttemptResult[run.Payload]) (outcome, error) {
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
