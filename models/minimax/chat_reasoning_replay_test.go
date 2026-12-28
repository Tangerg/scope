package minimax_test

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/models/minimax"
)

func TestChatReplaysThinking(t *testing.T) {
	user := chat.NewUserMessage(chat.NewTextPart("look up"))
	for _, test := range []struct {
		name string
		last string
		next chat.Message
	}{
		{
			name: "after a tool call",
			last: `"finish_reason":"tool_calls","delta":{"tool_calls":[{"id":"call-1","type":"function","function":{"name":"lookup","arguments":"{}"},"index":0}]}`,
			next: chat.NewToolMessage(chat.ToolResult{ID: "call-1", Name: "lookup", Output: tool.NewTextOutput("found")}),
		},
		{
			name: "after an answer",
			last: `"finish_reason":"stop","delta":{"content":"answer"}`,
			next: user,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			captured := make(chan []map[string]json.RawMessage, 2)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Messages []map[string]json.RawMessage `json:"messages"`
				}
				if err := jsonv2.UnmarshalRead(r.Body, &body); err != nil {
					t.Error(err)
				}
				captured <- body.Messages
				w.Header().Set("Content-Type", "text/event-stream")
				for _, choice := range []string{
					`"delta":{"role":"assistant","reasoning_content":"I need"}`,
					`"delta":{"reasoning_content":" a lookup."}`,
					test.last,
				} {
					fmt.Fprintf(w, "data: {\"id\":\"chat-1\",\"model\":\"MiniMax-M3\",\"choices\":[{\"index\":0,%s}]}\n\n", choice)
				}
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer server.Close()
			model, err := minimax.NewChatCompletions(t.Context(), minimax.ChatCompletionsConfig{
				APIKey: "test-key", BaseURL: server.URL, DefaultOptions: chat.Options{Model: minimax.ModelM3},
			})
			if err != nil {
				t.Fatal(err)
			}
			response, err := model.Call(t.Context(), &chat.Request{Messages: []chat.Message{user}})
			if err != nil {
				t.Fatal(err)
			}
			<-captured
			stored, err := jsonv2.Marshal(response.Message)
			if err != nil {
				t.Fatal(err)
			}
			var assistant chat.Message
			if err := jsonv2.Unmarshal(stored, &assistant); err != nil {
				t.Fatal(err)
			}
			if len(assistant.Parts) != 2 || assistant.Parts[0].Kind != chat.PartReasoning || assistant.Parts[0].Text != "I need a lookup." {
				t.Fatalf("stored message = %s", stored)
			}
			if _, err := model.Call(t.Context(), &chat.Request{Messages: []chat.Message{user, assistant, test.next}}); err != nil {
				t.Fatal(err)
			}
			messages := <-captured
			if len(messages) != 3 || string(messages[1]["reasoning_content"]) != `"I need a lookup."` {
				t.Fatalf("wire messages = %s", messages)
			}
		})
	}
}
