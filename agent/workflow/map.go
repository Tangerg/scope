package workflow

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"strconv"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

// MapConfig declares a Map from []I to []O. Child takes an I and returns an O.
type MapConfig[I, O any] struct {
	ID string

	Child run.ChildBinding

	// MaxConcurrency bounds the items that run at once and must be positive.
	MaxConcurrency uint32

	// MaxItems bounds the length of the input and must be positive.
	MaxItems uint32
}

// Map returns the Stage that runs Child once for each item and outputs the
// results in the order of the items. An empty input starts no child.
func Map[I, O any](config MapConfig[I, O]) (Stage, error) {
	child, limit := config.Child, config.MaxItems
	if !run.QualifiedName(config.ID).Valid() || !child.Valid() ||
		config.MaxConcurrency == 0 || config.MaxConcurrency > limit {
		return Stage{}, fmt.Errorf("%w: map %q requires a qualified ID, a bound Child, and MaxConcurrency between one and MaxItems", ErrInvalidStage, config.ID)
	}
	input, inputErr := jsonschema.For[[]I]()
	item, itemErr := jsonschema.For[I]()
	result, resultErr := jsonschema.For[O]()
	output, outputErr := jsonschema.For[[]O]()
	if err := errors.Join(inputErr, itemErr, resultErr, outputErr); err != nil {
		return Stage{}, fmt.Errorf("%w: map %q schemas: %w", ErrInvalidStage, config.ID, err)
	}
	if !accepts(child, item, result) {
		return Stage{}, fmt.Errorf("%w: map %q child schema mismatch", ErrInvalidStage, config.ID)
	}
	return Stage{
		shape: StageTopology{
			ID: config.ID, Kind: StageKindMap, InputSchema: input, OutputSchema: output,
			MaxConcurrency: config.MaxConcurrency, MaxItems: limit,
		},
		children:     []Branch{{Child: child}},
		retainsInput: true,
		open: func(_ cursor, encoded run.Payload) (batch, error) {
			items, err := splitItems(encoded, limit)
			if err != nil {
				return batch{}, err
			}
			members := make([]member, len(items))
			for index, value := range items {
				members[index] = member{id: strconv.Itoa(index), child: &child, input: value}
			}
			return batch{members: members, maxConcurrency: int(config.MaxConcurrency), finish: joinItems}, nil
		},
	}, nil
}

func splitItems(array run.Payload, limit uint32) ([]run.Payload, error) {
	decoder := jsontext.NewDecoder(bytes.NewReader(array.JSON()))
	if _, err := decoder.ReadToken(); err != nil {
		return nil, err
	}
	var items []run.Payload
	for decoder.PeekKind() != jsontext.KindEndArray {
		if uint64(len(items)) == uint64(limit) {
			return nil, fmt.Errorf("%w: at most %d items", ErrItemLimitExceeded, limit)
		}
		value, err := decoder.ReadValue()
		if err != nil {
			return nil, err
		}
		item, err := run.ParsePayload(value)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}

func joinItems(_ context.Context, results []AttemptResult[run.Payload]) (outcome, error) {
	outputs := make([]run.Payload, len(results))
	for index, result := range results {
		outputs[index], _ = result.Termination.Output()
	}
	array, err := run.EncodePayload(outputs)
	return outcome{value: array}, err
}
