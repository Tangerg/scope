package workflow

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

// MapConfig declares a bounded homogeneous item fan-out. The Stage input is
// []I, each exact child Program consumes one I and produces one O, and the
// Stage output is []O in original item order.
type MapConfig[I, O any] struct {
	// ID is unique within the Workflow and remains stable across restoration.
	ID string

	Child run.ChildBinding

	// WindowSize is the positive number of items started and settled as one
	// execution window before the next window begins. Only that window is
	// decoded into I values; snapshot recovery still validates the full input.
	WindowSize uint32

	// MaxItems is the positive maximum accepted input length.
	MaxItems uint32
}

type mapSource struct {
	maxItems   uint32
	decodeItem func(jsontext.Value) (run.Payload, error)
}

func (m mapSource) prepareInput(ctx context.Context, input run.Payload) (*fanoutInput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw := input.JSON()
	decoder := jsontext.NewDecoder(bytes.NewBuffer(raw))
	token, err := decoder.ReadToken()
	if err != nil || token.Kind() != jsontext.KindBeginArray {
		return nil, errors.Join(ErrInvalidExecutionState, err)
	}
	// Canonical payloads have no whitespace. The opening bracket, commas
	// and closing bracket delimit all items. MaxPayloadBytes fits in uint32.
	separators := []uint32{0}
	for decoder.PeekKind() != jsontext.KindEndArray {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if uint32(len(separators)-1) == m.maxItems {
			return nil, fmt.Errorf("%w: %w: maximum %d", ErrInvalidExecutionState, errMapMaxItemsExceeded, m.maxItems)
		}
		if err := decoder.SkipValue(); err != nil {
			return nil, fmt.Errorf("%w: map input: %w", ErrInvalidExecutionState, err)
		}
		separators = append(separators, uint32(decoder.InputOffset()))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &fanoutInput{value: input, count: uint32(len(separators) - 1), item: func(index uint32) (run.Payload, error) {
		start, end := separators[index]+1, separators[index+1]
		value, err := m.decodeItem(raw[start:end:end])
		if err != nil {
			return run.Payload{}, fmt.Errorf("%w: %w", ErrInvalidExecutionState, err)
		}
		return value, nil
	}}, nil
}

var errMapMaxItemsExceeded = errors.New("Map input exceeds its item limit")

// Each child receives the typed codec's output. ChildBinding.Spec validates it
// against the child's schema before the window can publish any effects.
func decodeMapItem[I any](raw jsontext.Value) (run.Payload, error) {
	value, err := jsonwire.Decode[I](raw)
	if err != nil {
		return run.Payload{}, err
	}
	return run.EncodePayload(value)
}

// Map constructs one bounded managed item fan-out Stage. Empty input is valid
// and produces a non-nil empty []O without creating child Processes.
func Map[I, O any](config MapConfig[I, O]) (Stage, error) {
	binding := config.Child
	if !run.QualifiedName(config.ID).Valid() || !binding.Valid() ||
		config.WindowSize == 0 || config.MaxItems == 0 || config.WindowSize > config.MaxItems {
		return Stage{}, ErrInvalidStage
	}
	schemas, err := mapSchemasFor[I, O](config.ID)
	if err != nil {
		return Stage{}, err
	}
	descriptor := binding.Program.Descriptor()
	if !schemas.itemInput.Equal(descriptor.InputSchema()) ||
		!schemas.itemOutput.Equal(descriptor.OutputSchema()) {
		return Stage{}, fmt.Errorf("%w: Map %q child schema mismatch", ErrInvalidStage, config.ID)
	}
	outputs := fanoutOutputs{kind: StageKindMap, stageID: config.ID, resultSchema: schemas.output}
	collect := func(ctx context.Context, _ run.Payload, itemOutputs []run.Payload) (run.Payload, error) {
		values, err := outputs.decode[O](ctx, itemOutputs)
		if err != nil {
			return run.Payload{}, err
		}
		return outputs.encodeResult(values)
	}
	return Stage{
		id: config.ID, kind: StageKindMap,
		inputSchema: schemas.input, outputSchema: schemas.output,
		children: []stageChild{{binding: binding}},
		fanout: fanoutStage{
			mapping:    &mapSource{maxItems: config.MaxItems, decodeItem: decodeMapItem[I]},
			windowSize: config.WindowSize, complete: collect,
		},
	}, nil
}

type mapSchemas struct {
	input      jsonschema.Schema
	itemInput  jsonschema.Schema
	itemOutput jsonschema.Schema
	output     jsonschema.Schema
}

func mapSchemasFor[I, O any](id string) (mapSchemas, error) {
	input, err := jsonschema.For[[]I]()
	if err != nil {
		return mapSchemas{}, fmt.Errorf("%w: Map %q input schema: %w", ErrInvalidStage, id, err)
	}
	itemInput, err := jsonschema.For[I]()
	if err != nil {
		return mapSchemas{}, fmt.Errorf("%w: Map %q item schema: %w", ErrInvalidStage, id, err)
	}
	itemOutput, err := jsonschema.For[O]()
	if err != nil {
		return mapSchemas{}, fmt.Errorf("%w: Map %q item output schema: %w", ErrInvalidStage, id, err)
	}
	output, err := jsonschema.For[[]O]()
	if err != nil {
		return mapSchemas{}, fmt.Errorf("%w: Map %q output schema: %w", ErrInvalidStage, id, err)
	}
	return mapSchemas{input: input, itemInput: itemInput, itemOutput: itemOutput, output: output}, nil
}
