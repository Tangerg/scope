package openai

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/Tangerg/scope/core/chat"

	openaisdk "github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/responses"
)

func TestCompletionUsageRequiresReportedTotals(t *testing.T) {
	for _, test := range []struct {
		wire  string
		known bool
	}{
		{`{}`, false}, {`{"prompt_tokens":3}`, false},
		{`{"prompt_tokens":0,"completion_tokens":0}`, true},
		{`{"prompt_tokens":3,"completion_tokens":2}`, true},
	} {
		var usage openaisdk.CompletionUsage
		if err := jsonv2.Unmarshal([]byte(test.wire), &usage); err != nil {
			t.Fatal(err)
		}
		if actual, mapErr := mapUsage(usage); mapErr != nil || (actual != nil) != test.known {
			t.Fatalf("accounting %s = %+v", test.wire, actual)
		}
	}
}

func TestUsageKeepsEveryReportedDetail(t *testing.T) {
	for _, protocol := range []struct {
		name, input, output string
		project             func([]byte) (*chat.Usage, error)
	}{
		{"chat completions", "prompt", "completion", func(wire []byte) (*chat.Usage, error) {
			var usage openaisdk.CompletionUsage
			if err := jsonv2.Unmarshal(wire, &usage); err != nil {
				return nil, err
			}
			return mapUsage(usage)
		}},
		{"responses", "input", "output", func(wire []byte) (*chat.Usage, error) {
			var usage responses.ResponseUsage
			if err := jsonv2.Unmarshal(wire, &usage); err != nil {
				return nil, err
			}
			return responsesUsage(usage)
		}},
	} {
		for _, test := range []struct {
			inputDetails, outputDetails string
			read, write, reasoning      *int64
		}{
			{`{}`, `{}`, nil, nil, nil},
			{`{"cached_tokens":0,"cache_write_tokens":0}`, `{"reasoning_tokens":0}`, new(int64(0)), new(int64(0)), new(int64(0))},
			{`{"cached_tokens":5,"cache_write_tokens":3}`, `{"reasoning_tokens":2}`, new(int64(5)), new(int64(3)), new(int64(2))},
		} {
			wire := fmt.Sprintf(`{"%[1]s_tokens":9,"%[2]s_tokens":4,"%[1]s_tokens_details":%[3]s,"%[2]s_tokens_details":%[4]s}`, protocol.input, protocol.output, test.inputDetails, test.outputDetails)
			got, err := protocol.project([]byte(wire))
			if err != nil {
				t.Fatal(err)
			}
			want := chat.Usage{InputTokens: 9, OutputTokens: 4, CacheReadInputTokens: test.read, CacheWriteInputTokens: test.write, ReasoningTokens: test.reasoning}
			if !reflect.DeepEqual(got, &want) {
				t.Errorf("%s: %s = %+v, want %+v", protocol.name, wire, got, want)
			}
		}
	}
}

func TestUsageRejectsCoercedProviderCounters(t *testing.T) {
	for _, amount := range []string{`true`, `"4"`, `0.5`, `9223372036854775808`, `-1`} {
		var chatUsage openaisdk.CompletionUsage
		var responsesUsageValue responses.ResponseUsage
		if err := jsonv2.Unmarshal([]byte(`{"prompt_tokens":4,"completion_tokens":1,"prompt_tokens_details":{"cached_tokens":`+amount+`}}`), &chatUsage); err != nil {
			t.Fatal(err)
		}
		if err := jsonv2.Unmarshal([]byte(`{"input_tokens":`+amount+`,"output_tokens":1}`), &responsesUsageValue); err != nil {
			t.Fatal(err)
		}
		for _, project := range []func() (*chat.Usage, error){func() (*chat.Usage, error) { return mapUsage(chatUsage) }, func() (*chat.Usage, error) { return responsesUsage(responsesUsageValue) }} {
			if got, err := project(); got != nil || !errors.Is(err, chat.ErrInvalidResponse) {
				t.Fatalf("malformed usage %s became %+v, %v", amount, got, err)
			}
		}
	}
}
