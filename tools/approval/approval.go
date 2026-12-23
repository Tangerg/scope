// Package approval asks for a yes or no before a tool runs. The question is a
// [tool.InputRequest], so the call can wait for the answer and resume. A call
// without an idempotency key is rejected.
package approval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/jsonschema"
)

type Config struct {
	Tool   tool.Tool
	Prompt string
}

type Tool struct {
	next   tool.Tool
	bound  tool.Binding
	prompt string
	answer jsonschema.Schema
}

func New(config Config) (*Tool, error) {
	const maxPromptBytes = 1024
	if len(config.Prompt) > maxPromptBytes || !utf8.ValidString(config.Prompt) || strings.TrimSpace(config.Prompt) == "" {
		return nil, fmt.Errorf("approval: a non-blank UTF-8 prompt of at most %d bytes is required", maxPromptBytes)
	}
	bound, err := tool.Bind(config.Tool)
	if err != nil {
		return nil, err
	}
	answer, err := jsonschema.For[bool]()
	if err != nil {
		return nil, err
	}
	return &Tool{next: config.Tool, bound: bound, prompt: config.Prompt, answer: answer}, nil
}

func (t *Tool) Definition() tool.Definition { return t.bound.Contract().Definition() }

func (t *Tool) InputValidator() func([]byte) error { return t.bound.Contract().InputValidator() }

func (t *Tool) Unwrap() tool.Tool { return t.next }

type approvalPrompt struct {
	Text      string          `json:"text"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
}

type approvalIntent struct {
	Tool   tool.Definition
	Key    tool.IdempotencyKey
	Input  string
	Prompt string
}

type checkpoint struct {
	Digest  string             `json:"digest"`
	Pending *tool.InputRequest `json:"pending,omitzero"`
}

func (t *Tool) Call(ctx context.Context, invocation tool.Invocation) (tool.Result, error) {
	if err := ctx.Err(); err != nil {
		return tool.Result{}, err
	}
	admission := tool.Admission{IdempotencyKey: invocation.IdempotencyKey()}
	if admission.IdempotencyKey == "" {
		return tool.Result{}, tool.FailureFromCause(tool.FailureKindRejected, errors.New("approval requires a managed call identity"))
	}
	definition, input := t.Definition(), invocation.Arguments()
	intent, err := jsonv2.Marshal(approvalIntent{Tool: definition, Key: admission.IdempotencyKey, Input: input, Prompt: t.prompt}, jsonv2.Deterministic(true))
	if err != nil {
		return tool.Result{}, err
	}
	digest := sha256.Sum256(intent)
	state := checkpoint{Digest: hex.EncodeToString(digest[:])}
	continuation, resumes := invocation.Continuation()
	if !resumes {
		prompt, encodeErr := jsonv2.Marshal(approvalPrompt{Text: t.prompt, Tool: definition.Name, Arguments: json.RawMessage(input)})
		if encodeErr != nil {
			return tool.Result{}, encodeErr
		}
		return t.wait(state, prompt, t.answer)
	}
	var recorded checkpoint
	if decodeErr := jsonv2.Unmarshal(continuation.State(), &recorded, jsonv2.RejectUnknownMembers(true)); decodeErr != nil || recorded.Digest != state.Digest {
		return tool.Result{}, tool.FailureFromCause(tool.FailureKindRejected, errors.New("approval does not match this invocation"))
	}
	if recorded.Pending != nil {
		resumed, checkErr := recorded.Pending.Continuation(continuation.Response())
		if checkErr != nil {
			return tool.Result{}, checkErr
		}
		admission.Continuation = &resumed
	} else {
		var approve *bool
		if decodeErr := jsonv2.Unmarshal(continuation.Response(), &approve); decodeErr != nil || approve == nil || !*approve {
			return tool.Result{}, tool.FailureFromCause(tool.FailureKindRejected, errors.New("approval was declined"))
		}
	}
	inner, err := t.bound.Contract().Prepare(tool.Request{Name: definition.Name, Arguments: input}, admission)
	if err != nil {
		return tool.Result{}, err
	}
	result, err := t.bound.Call(ctx, inner)
	if err != nil || result.InputRequest == nil {
		return result, err
	}
	state.Pending = result.InputRequest
	return t.wait(state, state.Pending.Prompt(), state.Pending.ResponseSchema())
}

func (t *Tool) wait(state checkpoint, prompt json.RawMessage, answer jsonschema.Schema) (tool.Result, error) {
	raw, err := jsonv2.Marshal(state, jsonv2.Deterministic(true))
	if err != nil {
		return tool.Result{}, err
	}
	request, err := tool.NewInputRequest(tool.InputRequestConfig{Prompt: prompt, ResponseSchema: answer, ContinuationState: raw})
	if err != nil {
		return tool.Result{}, err
	}
	return tool.Result{InputRequest: &request}, nil
}
