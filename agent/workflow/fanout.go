package workflow

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

// fanoutInput reads members from the immutable stage input. Its map offsets
// are local to this execution and never enter a checkpoint.
type fanoutInput struct {
	value run.Payload
	count uint32
	item  func(uint32) (run.Payload, error)
}

func (f *fanoutInput) windowLen(start int, limit uint32) (int, error) {
	if uint64(start) > uint64(f.count) || (uint32(start) != f.count && uint32(start)%limit != 0) {
		return 0, fmt.Errorf("%w: fan-out window at %d does not tile %d members", ErrInvalidExecutionState, start, f.count)
	}
	return int(min(limit, f.count-uint32(start))), nil
}

func (f *fanoutInput) itemAt(ctx context.Context, index uint32) (run.Payload, error) {
	if err := ctx.Err(); err != nil {
		return run.Payload{}, err
	}
	if index >= f.count {
		return run.Payload{}, ErrInvalidExecutionState
	}
	return f.item(index)
}

type fanoutStage struct {
	mapping    *mapSource
	windowSize uint32
	// complete receives the Stage input with the member outputs, so members
	// never carry the input forward themselves.
	complete func(ctx context.Context, input run.Payload, outputs []run.Payload) (run.Payload, error)
}

type fanoutOutputs struct {
	kind         StageKind
	stageID      string
	resultSchema jsonschema.Schema
}

func (f fanoutOutputs) decode[T any](ctx context.Context, encodedOutputs []run.Payload) ([]T, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	values := make([]T, len(encodedOutputs))
	for index, encoded := range encodedOutputs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		decoded, err := encoded.Decode[T]()
		if err != nil {
			return nil, fmt.Errorf("%s %q %s %d decode output: %w", f.kind, f.stageID, f.kind.fanoutMemberNoun(), index, err)
		}
		values[index] = decoded
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return values, nil
}

func (f fanoutOutputs) encodeResult[O any](result O) (run.Payload, error) {
	erased, err := encodeConforming(f.resultSchema, result)
	if err != nil {
		return run.Payload{}, fmt.Errorf("%s %q result: %w", f.kind, f.stageID, err)
	}
	return erased, nil
}
