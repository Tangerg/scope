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

// MapConfig declares a bounded homogeneous item fan-out. The Stage input is
// []I, each child consumes one I and produces one O, and the Stage output is
// []O in item order. I and O only declare those contracts: a Map hands JSON
// values between children without decoding them.
type MapConfig[I, O any] struct {
	// ID is unique within the Workflow and remains stable across restoration.
	ID string

	Child run.ChildBinding

	// MaxConcurrency is the positive number of items that may run at once. The
	// next one starts as soon as a running one ends.
	MaxConcurrency uint32

	// MaxItems is the positive maximum accepted input length.
	MaxItems uint32
}

// Map constructs the Stage that runs Child once per input item. Empty input is
// valid and produces an empty []O without starting any child.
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
			return batch{members: members, parallel: int(config.MaxConcurrency), finish: joinItems}, nil
		},
	}, nil
}

// splitItems reads the elements of a JSON array. It stops at the limit, so an
// oversized input costs no more than an admissible one.
func splitItems(array run.Payload, limit uint32) ([]run.Payload, error) {
	decoder := jsontext.NewDecoder(bytes.NewReader(array.JSON()))
	if opening, err := decoder.ReadToken(); err != nil || opening.Kind() != jsontext.KindBeginArray {
		return nil, errors.Join(ErrInvalidExecutionState, err)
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

// joinItems needs no contract check: every output already met the item schema
// at its child's completion.
func joinItems(_ context.Context, outputs []run.Payload) (outcome, error) {
	array, err := run.EncodePayload(outputs)
	return outcome{value: array}, err
}
