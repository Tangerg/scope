package workflow

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

// LoopPredicate is the completion test evaluated after each successful body
// child Process. Like TransformFunc it runs inside the replayed Step, so it
// must be bounded, deterministic and side-effect-free, and it takes no context.
type LoopPredicate[T any] func(value T) (bool, error)

// LoopResult is the exact semantic output of a Loop Stage. Satisfied is false
// when MaxIterations was exhausted; that outcome is still a valid completion.
type LoopResult[T any] struct {
	// Value is the output of the last completed body iteration.
	Value T `json:"value"`
	// Iterations counts completed body iterations; a Loop always runs one.
	Iterations uint64 `json:"iterations"`
	Satisfied  bool   `json:"satisfied"`
}

type LoopConfig[T any] struct {
	// ID is unique within the Workflow and remains stable across restoration.
	ID string

	Body run.ChildBinding

	// MaxIterations bounds body child Processes. Its zero value is unlimited;
	// a finite zero is rejected because a Loop runs its body at least once.
	MaxIterations run.Quota

	Until LoopPredicate[T]
}

// Loop constructs the Stage that runs Body on its own output, at least once,
// until the Until predicate holds. Body must accept and produce exactly T; the
// Stage itself produces LoopResult[T].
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
			if at.Branch != "" || at.Iteration == 0 || !limit.Allows(at.Iteration) {
				return batch{}, fmt.Errorf("%w: iteration %d is not one the loop runs", ErrInvalidExecutionState, at.Iteration)
			}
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
