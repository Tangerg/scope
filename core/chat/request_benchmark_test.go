package chat_test

import (
	jsonv2 "encoding/json/v2"
	"fmt"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	toolcontract "github.com/Tangerg/scope/core/tool"
)

func BenchmarkRequestJSONHistory(b *testing.B) {
	for _, count := range []int{16, 64, 256} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			messages := make([]chat.Message, 0, count*3)
			for i := range count {
				call := chat.ToolCall{ID: fmt.Sprint(i), Name: "lookup", Arguments: `{"key":"value"}`}
				messages = append(messages, chat.NewUserMessage(chat.NewTextPart(strings.Repeat("question ", 128))), chat.NewAssistantMessage(chat.NewToolCallPart(call)), chat.NewToolMessage(chat.ToolResult{ID: call.ID, Name: call.Name, Output: toolcontract.NewTextOutput(strings.Repeat("evidence ", 128))}))
			}
			request, err := chat.NewRequest(messages...)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := jsonv2.Marshal(request); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkRequestWithOutputSchema(b *testing.B) {
	format, err := chat.NewJSONSchemaOutputFormat(chat.JSONSchemaConfig{
		Name:   "trip",
		Schema: []byte(`{"type":"object","properties":{"title":{"type":"string","minLength":1},"nights":{"type":"integer","minimum":1},"items":{"type":"array","items":{"type":"string"}}},"required":["title","nights","items"],"additionalProperties":false}`),
	})
	if err != nil {
		b.Fatal(err)
	}
	request := &chat.Request{
		Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("plan a trip"))},
		Options:  chat.Options{OutputFormat: &format},
	}
	b.Run("CloneAndValidate", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if err := request.Clone().Validate(); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Marshal", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := jsonv2.Marshal(request); err != nil {
				b.Fatal(err)
			}
		}
	})
}
