package workflow

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

// fanoutInput is an execution-local view of the current stage input. It cannot
// advance progress, and is discarded when the owning stage finishes.
type fanoutInput interface {
	count() uint32
	windowInputs(ctx context.Context, start, windowSize uint32) ([]run.Payload, error)
}

// fanoutWindowLen is how many of count members the window at start covers:
// windows tile the members in windowSize steps, and only the last is short.
func fanoutWindowLen(start, count, windowSize uint32) uint32 {
	return min(windowSize, count-start)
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
