package workflow

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

// LoopPredicate reports whether a Loop ends after an iteration that returned
// value. It keeps the rules for Step callbacks of
// [github.com/Tangerg/scope/agent].
type LoopPredicate[T any] func(value T) (bool, error)

// LoopResult is the output of a Loop. Satisfied is false if MaxIterations ended
// the Loop.
type LoopResult[T any] struct {
	// Value is the output of the last iteration.
	Value      T      `json:"value"`
	Iterations uint64 `json:"iterations"`
	Satisfied  bool   `json:"satisfied"`
}

type LoopConfig[T any] struct {
	ID string

	Body run.ChildBinding

	// MaxIterations bounds the iterations. The zero value is unlimited, and a
	// limit of zero is an error.
	MaxIterations run.Quota

	Until LoopPredicate[T]
}

// Loop returns the Stage that runs Body on the current value, and then on its
// own output, until Until reports true. Body takes and returns a T.
func Loop[T any](config LoopConfig[T]) (Stage, error) {
	body, limit, until := config.Body, config.MaxIterations, config.Until
	if !run.QualifiedName(config.ID).Valid() || !body.Valid() || !limit.Allows(1) || until == nil {
		return Stage{}, fmt.Errorf("%w: loop %q requires a qualified ID, a bound Body, an Until predicate, and MaxIterations above zero", ErrInvalidStage, config.ID)
	}
	schema, schemaErr := jsonschema.For[T]()
	result, resultErr := jsonschema.For[LoopResult[T]]()
	if err := errors.Join(schemaErr, resultErr); err != nil {
		return Stage{}, fmt.Errorf("%w: loop %q schemas: %w", ErrInvalidStage, config.ID, err)
	}
	if !accepts(body, schema, schema) {
		return Stage{}, fmt.Errorf("%w: loop %q body must have an exact T-to-T contract", ErrInvalidStage, config.ID)
	}
	return Stage{
		shape:        StageTopology{ID: config.ID, Kind: StageKindLoop, InputSchema: schema, OutputSchema: result, MaxIterations: &limit},
		children:     []Branch{{Child: body}},
		runsHostCode: true,
		begin:        func(run.Payload) (cursor, error) { return cursor{Iteration: 1}, nil },
		open: func(at cursor, input run.Payload) (batch, error) {
			iteration := member{id: strconv.FormatUint(at.Iteration, 10), child: &body, input: input}
			return lone(iteration, func(output run.Payload) (outcome, error) {
				value, err := output.Decode[T]()
				if err != nil {
					return outcome{}, err
				}
				satisfied, err := until(value)
				if err != nil {
					return outcome{}, fmt.Errorf("predicate: %w", err)
				}
				if !satisfied && limit.Allows(at.Iteration, 1) {
					return outcome{value: output, repeatAt: &cursor{Iteration: at.Iteration + 1}}, nil
				}
				return conclude(result, LoopResult[T]{Value: value, Iterations: at.Iteration, Satisfied: satisfied})
			}), nil
		},
	}, nil
}
