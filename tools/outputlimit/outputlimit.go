// Package outputlimit bounds the result a tool contributes to model context.
package outputlimit

import (
	"context"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"slices"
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
	size, err := encodedSize(result.Output)
	if err != nil {
		return tool.Result{}, tool.FailureFromCause(tool.FailureKindFailed, err)
	}
	if size <= t.max {
		return result, nil
	}
	marker := fmt.Sprintf("Tool result truncated (%d original bytes).", size)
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
	preview, _ := textSpan(text, t.max-len(header)-asciiWidth['\n'])
	if preview != "" {
		marker += "\n" + preview
	}
	return tool.Result{Output: tool.NewTextOutput(marker)}, nil
}

func (t *Tool) limitFailure(cause error) error {
	failure, known := tool.ClassifyFailure(cause)
	if !known {
		return cause
	}
	size, err := encodedSize(failure.Output())
	if err != nil {
		return errors.Join(cause, err)
	}
	if size <= t.max {
		return cause
	}
	bounded, err := tool.NewFailure(tool.FailureConfig{
		Kind: failure.Kind(), Cause: failure.Cause(),
		Output: tool.NewTextOutput(fmt.Sprintf("Tool error output truncated (%d original bytes).", size)),
	})
	if err != nil {
		return errors.Join(cause, err)
	}
	return bounded
}

// Measure text separately so the JSON encoder never needs a second full copy
// of a long report. Non-empty placeholders preserve field presence, citations,
// metadata and the rest of the real wire representation.
func encodedSize(output tool.Output) (int, error) {
	output.Content = slices.Clone(output.Content)
	extra := 0
	for i := range output.Content {
		block := &output.Content[i]
		if block.Text != "" {
			_, size := textSpan(block.Text, math.MaxInt)
			block.Text = "x"
			extra += size - len(block.Text)
		}
	}
	encoded, err := jsonv2.Marshal(output)
	return len(encoded) + extra, err
}

// Minimal JSON quoting preserves every non-ASCII rune. Derive the ASCII widths
// from the encoder, including the short escapes for newline and tab.
var asciiWidth = func() [utf8.RuneSelf]int {
	var widths [utf8.RuneSelf]int
	var buf [8]byte
	for i := range widths {
		quoted, err := jsontext.AppendQuote(buf[:0], string(rune(i)))
		if err != nil {
			panic(err)
		}
		widths[i] = len(quoted) - 2
	}
	return widths
}()

func textSpan(text string, budget int) (string, int) {
	size := 0
	for offset, r := range text {
		width := utf8.RuneLen(r)
		if r < utf8.RuneSelf {
			width = asciiWidth[r]
		}
		if width > budget-size {
			return text[:offset], size
		}
		size += width
	}
	return text, size
}
