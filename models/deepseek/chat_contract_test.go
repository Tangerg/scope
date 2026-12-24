package deepseek_test

import (
	jsonv2 "encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/models/deepseek"
)

func TestThinkingUsesEffectiveCoreOptions(t *testing.T) {
	for _, test := range []struct {
		name        string
		effort      chat.ReasoningEffort
		topP        *float64
		temperature *float64
		wantErr     string
	}{
		{name: "none permits temperature", effort: "none", temperature: new(0.7)},
		{name: "thinking ignores temperature", effort: "max", temperature: new(0.7), wantErr: "options.temperature has no effect"},
		{name: "default thinking ignores temperature", temperature: new(0.7), wantErr: "options.temperature has no effect"},
		{name: "minimal alias", effort: "minimal", wantErr: "as another level"},
		{name: "medium alias", effort: "medium", wantErr: "as another level"},
		{name: "xhigh alias", effort: "xhigh", wantErr: "as another level"},
		{name: "ultra alias", effort: "ultra", wantErr: "as another level"},
		{name: "level of DeepSeek", effort: "low", topP: new(0.8)},
	} {
		for _, defaults := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/defaults=%v", test.name, defaults), func(t *testing.T) {
				calls := 0
				server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
					calls++
					var body map[string]any
					if err := jsonv2.UnmarshalRead(request.Body, &body); err != nil {
						t.Error(err)
					}
					if test.effort != "" && body["reasoning_effort"] != string(test.effort) {
						t.Errorf("reasoning_effort = %v", body["reasoning_effort"])
					}
					if test.topP != nil && body["top_p"] != *test.topP {
						t.Errorf("top_p = %v", body["top_p"])
					}
					if test.temperature != nil && body["temperature"] != *test.temperature {
						t.Errorf("temperature = %v", body["temperature"])
					}
					if _, exists := body["thinking"]; exists {
						t.Errorf("duplicate thinking toggle = %v", body["thinking"])
					}
					writer.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(writer, "data: {\"id\":\"chat-1\",\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", body["model"])
				}))
				defer server.Close()
				options := chat.Options{Model: deepseek.ModelFlash, ReasoningEffort: test.effort, TopP: test.topP, Temperature: test.temperature}
				config := deepseek.ChatCompletionsConfig{APIKey: "test", BaseURL: server.URL}
				request := &chat.Request{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("hello"))}}
				if defaults {
					config.DefaultOptions = options
				} else {
					request.Options = options
				}
				model, err := deepseek.NewChatCompletions(t.Context(), config)
				if err == nil {
					_, err = model.Call(t.Context(), request)
				}
				if test.wantErr != "" {
					if err == nil || !strings.Contains(err.Error(), test.wantErr) || calls != 0 {
						t.Fatalf("err=%v calls=%d", err, calls)
					}
				} else if err != nil || calls != 1 {
					t.Fatalf("err=%v calls=%d", err, calls)
				}
			})
		}
	}
}
