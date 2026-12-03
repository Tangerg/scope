package workflow

import (
	"context"
	"fmt"
	"math"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

// ForkReducer combines the Fork's input with its branch outputs in
// declaration order; branches therefore return only what they add. Like
// TransformFunc it runs inside the replayed Step, so it must be bounded,
// deterministic and side-effect-free, takes no context, and must never retain
// the slice.
type ForkReducer[I, B, O any] func(input I, branchOutputs []B) (O, error)

type ForkBranch struct {
	ID    string
	Child run.ChildBinding
}

type ForkConfig[I, B, O any] struct {
	// ID is unique within the Workflow and remains stable across restoration.
	ID string

	// Branches is a non-empty list in stable declaration order. Every branch
	// accepts I and produces B.
	Branches []ForkBranch

	// WindowSize is the positive number of branches started and settled as one
	// execution window before the next window begins.
	WindowSize uint32

	Reduce ForkReducer[I, B, O]
}

type forkInputValue struct {
	payload     run.Payload
	branchCount uint32
}

func (f forkInputValue) count() uint32 { return f.branchCount }

func (f forkInputValue) windowInputs(ctx context.Context, start, windowSize uint32) ([]run.Payload, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if start > f.branchCount {
		return nil, ErrInvalidExecutionState
	}
	var inputs []run.Payload
	if size := fanoutWindowLen(start, f.branchCount, windowSize); size > 0 {
		inputs = make([]run.Payload, size)
	}
	for index := range inputs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		inputs[index] = f.payload
	}
	return inputs, nil
}

// Fork constructs one windowed managed fan-out Stage. Branch inputs and
// outputs are homogeneous; heterogeneous work can be wrapped by child
// Workflows that expose a shared contract.
func Fork[I, B, O any](config ForkConfig[I, B, O]) (Stage, error) {
	if !run.QualifiedName(config.ID).Valid() || len(config.Branches) == 0 ||
		uint64(len(config.Branches)) > math.MaxUint32 || config.Reduce == nil ||
		config.WindowSize == 0 || uint64(config.WindowSize) > uint64(len(config.Branches)) {
		return Stage{}, ErrInvalidStage
	}
	inputSchema, err := jsonschema.For[I]()
	if err != nil {
		return Stage{}, fmt.Errorf("%w: Fork %q input schema: %w", ErrInvalidStage, config.ID, err)
	}
	branchSchema, err := jsonschema.For[B]()
	if err != nil {
		return Stage{}, fmt.Errorf("%w: Fork %q branch schema: %w", ErrInvalidStage, config.ID, err)
	}
	outputSchema, err := jsonschema.For[O]()
	if err != nil {
		return Stage{}, fmt.Errorf("%w: Fork %q output schema: %w", ErrInvalidStage, config.ID, err)
	}
	children, err := namedChildren(config.ID, config.Branches, inputSchema, branchSchema)
	if err != nil {
		return Stage{}, err
	}
	reducer := config.Reduce
	outputs := fanoutOutputs{kind: StageKindFork, stageID: config.ID, resultSchema: outputSchema}
	reduce := func(ctx context.Context, input run.Payload, branchOutputs []run.Payload) (run.Payload, error) {
		value, err := input.Decode[I]()
		if err != nil {
			return run.Payload{}, fmt.Errorf("Fork %q input: %w", config.ID, err)
		}
		values, err := outputs.decode[B](ctx, branchOutputs)
		if err != nil {
			return run.Payload{}, err
		}
		result, err := reducer(value, values)
		if err != nil {
			return run.Payload{}, fmt.Errorf("Fork %q reducer: %w", config.ID, err)
		}
		return outputs.encodeResult(result)
	}
	return Stage{
		id: config.ID, kind: StageKindFork,
		inputSchema: inputSchema, outputSchema: outputSchema,
		children: children,
		fanout:   fanoutStage{windowSize: config.WindowSize, complete: reduce},
	}, nil
}
