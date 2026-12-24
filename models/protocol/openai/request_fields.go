package openai

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"github.com/Tangerg/scope/core/metadata"
)

const (
	chatFieldModel             = "model"
	chatFieldMessages          = "messages"
	chatFieldTools             = "tools"
	chatFieldFunctions         = "functions"
	chatFieldFunctionCall      = "function_call"
	chatFieldParallelToolCalls = "parallel_tool_calls"
	chatFieldResponseFormat    = "response_format"
	chatFieldStop              = "stop"
	chatFieldStream            = "stream"
	chatFieldToolChoice        = "tool_choice"
	chatFieldOutputCount       = "n"
)

const chatFieldTopK = "top_k"

// RequestFields holds top-level request fields that Core does not have. A field
// that Core owns is an error. Numbers decode as json.Number.
type RequestFields map[string]any

func validateChatExtraField(name string) error {
	if name == "" || strings.TrimSpace(name) != name {
		return errors.New("openai: extra field name is required and must not have surrounding whitespace")
	}
	switch name {
	case chatFieldModel, chatFieldMessages, chatFieldTools, chatFieldFunctions, chatFieldFunctionCall, string(ChatOptionFrequencyPenalty), string(TokenLimitMaxTokens), string(TokenLimitMaxCompletionTokens), chatFieldParallelToolCalls, string(ChatOptionPresencePenalty), string(ChatOptionReasoningEffort), chatFieldResponseFormat, chatFieldStop, chatFieldStream, string(ChatOptionTemperature), chatFieldToolChoice, chatFieldTopK, string(ChatOptionTopP):
		return fmt.Errorf("openai: extra field %q: %w", name, metadata.ErrCoreOwnedField)
	case chatFieldOutputCount:
		return fmt.Errorf("openai: extra field %q is unsupported; Core Chat produces one output", name)
	default:
		return nil
	}
}

func decodeRequestFields(values metadata.Extensions, key string, reserved ...string) (RequestFields, error) {
	native, _, err := values.Decode[metadata.Map](key)
	if err != nil {
		return nil, err
	}
	return requestFieldsOf(native, key, reserved...)
}

func requestFieldsOf(native metadata.Map, key string, reserved ...string) (RequestFields, error) {
	fields, err := native.Values()
	if err != nil {
		return nil, fmt.Errorf("openai: extension %q: %w", key, err)
	}
	for _, name := range reserved {
		if _, exists := fields[name]; exists {
			return nil, fmt.Errorf("openai: extension %q field %q: %w", key, name, metadata.ErrCoreOwnedField)
		}
	}
	return fields, nil
}

func schemaFields(schema json.RawMessage) (map[string]any, error) {
	var fields metadata.Map
	if err := jsonv2.Unmarshal(schema, &fields); err != nil {
		return nil, err
	}
	return fields.RawValues(), nil
}
