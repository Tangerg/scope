// Package outputlimit bounds the result a tool contributes to model context.
package outputlimit

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/jsonschema"
)

// Store archives an immutable original output. It returns a reference the
// Host can resolve, using the call key for idempotence across recovery.
type Store interface {
	Save(ctx context.Context, key tool.IdempotencyKey, output tool.Output) (string, error)
}

type Config struct {
	Tool     tool.Tool
	MaxBytes int
	Store    Store
}

type Tool struct {
	bound tool.Binding
	max   int
	store Store
}

func New(config Config) (*Tool, error) {
	if config.MaxBytes < 256 || config.Store != nil && lo.IsNil(config.Store) {
		return nil, errors.New("outputlimit: requires at least 256 bytes and a valid optional archive store")
	}
	bound, err := tool.Bind(config.Tool)
	if err != nil {
		return nil, err
	}
	return &Tool{bound: bound, max: config.MaxBytes, store: config.Store}, nil
}

func (t *Tool) Definition() tool.Definition {
	definition := t.bound.Contract().Definition()
	// The original typed result is validated by the inner binding. A clipped
	// result has a different shape and makes no promise about those details.
	definition.OutputSchema = jsonschema.Schema{}
	if t.store != nil && definition.Effect == tool.EffectSafe {
		definition.Effect = tool.EffectIdempotent
	}
	return definition
}

func (t *Tool) InputValidator() func([]byte) error {
	contract := t.bound.Contract()
	return func(input []byte) error {
		_, err := contract.Prepare(tool.Request{Name: contract.Name(), Arguments: string(input)}, tool.Admission{})
		return err
	}
}

func (t *Tool) Call(ctx context.Context, invocation tool.Invocation) (tool.Result, error) {
	admission := tool.Admission{IdempotencyKey: invocation.IdempotencyKey()}
	if resumed, ok := invocation.Continuation(); ok {
		admission.Continuation = &resumed
	}
	if t.store != nil && admission.IdempotencyKey == "" {
		return tool.Result{}, tool.FailureFromCause(tool.FailureKindRejected, errors.New("archiving a tool result requires a managed call identity"))
	}
	call, err := t.bound.Contract().Prepare(tool.Request{Name: t.bound.Contract().Name(), Arguments: string(invocation.Arguments())}, admission)
	if err != nil {
		return tool.Result{}, err
	}
	result, err := t.bound.Call(ctx, call)
	if err != nil {
		return tool.Result{}, t.limitFailure(err)
	}
	if result.InputRequest != nil {
		return result, nil
	}
	encoded, err := jsonv2.Marshal(result.Output)
	if err != nil {
		return tool.Result{}, tool.FailureFromCause(tool.FailureKindFailed, err)
	}
	if len(encoded) <= t.max {
		return result, nil
	}
	marker := fmt.Sprintf("Tool result truncated (%d original bytes).", len(encoded))
	if t.store != nil {
		reference, storageErr := t.store.Save(ctx, admission.IdempotencyKey, result.Output.Clone())
		if storageErr != nil {
			failure, buildErr := tool.NewFailure(tool.FailureConfig{Kind: tool.FailureKindFailed, Cause: storageErr, Output: tool.NewTextOutput("The tool completed but its full result could not be archived.")})
			if buildErr != nil {
				return tool.Result{}, errors.Join(storageErr, buildErr)
			}
			return tool.Result{}, failure
		}
		if strings.TrimSpace(reference) == "" || !utf8.ValidString(reference) {
			return tool.Result{}, tool.FailureFromCause(tool.FailureKindFailed, errors.New("archive returned an invalid tool result reference"))
		}
		marker += " Full result: " + reference
	}
	header, err := jsonv2.Marshal(tool.NewTextOutput(marker))
	if err != nil || len(header) > t.max {
		return tool.Result{}, tool.FailureFromCause(tool.FailureKindFailed, errors.New("tool result reference exceeds the output limit"))
	}
	text, ok := result.Output.Text()
	if !ok {
		return tool.Result{Output: tool.NewTextOutput(marker)}, nil
	}
	// JSON escaping can expand the preview by up to six bytes per input byte.
	size := min(len(text), max(0, (t.max-len(header)-2)/6))
	for size > 0 && size < len(text) && !utf8.RuneStart(text[size]) {
		size--
	}
	if size > 0 {
		marker += "\n" + text[:size]
	}
	return tool.Result{Output: tool.NewTextOutput(marker)}, nil
}

func (t *Tool) limitFailure(cause error) error {
	failure, known := tool.ClassifyFailure(cause)
	if !known {
		return cause
	}
	wire, err := jsonv2.Marshal(failure.Output())
	if err != nil || len(wire) <= t.max {
		return cause
	}
	bounded, err := tool.NewFailure(tool.FailureConfig{
		Kind: failure.Kind(), Cause: failure.Cause(),
		Output: tool.NewTextOutput(fmt.Sprintf("Tool error output truncated (%d original bytes).", len(wire))),
	})
	if err != nil {
		return errors.Join(cause, err)
	}
	return bounded
}
