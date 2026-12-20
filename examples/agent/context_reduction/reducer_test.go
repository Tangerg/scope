package main

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/Tangerg/scope/jsonschema"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/core/chat"
	corecontent "github.com/Tangerg/scope/core/content"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/modeltest"
	toolcontract "github.com/Tangerg/scope/core/tool"
)

func duplicateRequest() *chat.Request {
	messages := []chat.Message{chat.NewSystemMessage(contextRule), chat.NewUserMessage(chat.NewTextPart(contextGoal))}
	for _, id := range []string{"first", "second", "third"} {
		messages = append(messages,
			chat.NewAssistantMessage(chat.NewToolCallPart(chat.ToolCall{ID: id, Name: "read_report", Arguments: `{"index":0}`})),
			chat.NewToolMessage(chat.ToolResult{ID: id, Name: "read_report", Output: toolcontract.NewTextOutput(strings.Repeat("evidence ", 256))}),
		)
	}
	return &chat.Request{Messages: messages,
		Tools:      []toolcontract.Definition{{Name: "read_report", InputSchema: jsonschema.MustParse(json.RawMessage(`{"type":"object"}`))}},
		ToolChoice: &chat.ToolChoice{Mode: chat.ToolChoiceAuto}, Options: chat.Options{MaxOutputTokens: new(int64(128))},
	}
}

func TestDuplicateOutputReductionPreservesEvidenceAndPairing(t *testing.T) {
	request := duplicateRequest()
	effective := request.Clone()
	prepared, err := reduceDuplicateOutputs(effective)
	if err != nil {
		t.Fatal(err)
	}
	messages := prepared.Messages
	expected := request.Clone()
	encoded, err := jsonv2.Marshal(duplicateOutputReference{ToolCallID: "first"})
	if err != nil {
		t.Fatal(err)
	}
	for _, index := range []int{5, 7} {
		expected.Messages[index].Parts[0].ToolResult.Output = toolcontract.NewTextOutput(string(encoded))
	}
	if !reflect.DeepEqual(messages, expected.Messages) {
		t.Fatal("reduction changed more than duplicate output bodies")
	}
	if validateErr := effective.Validate(); validateErr != nil {
		t.Fatal(validateErr)
	}
	again := effective.Clone()
	if changes, reduceErr := reduceDuplicateOutputs(again); reduceErr != nil || changes.Messages != nil || !reflect.DeepEqual(again, effective) {
		t.Fatalf("reduction is not idempotent: %v", reduceErr)
	}
	messages[0].Parts[0].Text = "changed"
	if request.Messages[0].Text() != contextRule {
		t.Fatal("reduction retained mutable input aliases")
	}
}

func TestDuplicateOutputReductionLeavesProtectedValuesIntact(t *testing.T) {
	attachment, err := media.NewURI("image/png", "https://example.com/evidence.png")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		change func(*chat.Request)
	}{
		{"different output", func(r *chat.Request) { r.Messages[5].Parts[0].ToolResult.Output.Content[0].Text += "new evidence" }},
		{"different tool", func(r *chat.Request) {
			r.Messages[4].Parts[0].ToolCall.Name, r.Messages[5].Parts[0].ToolResult.Name = "another_reader", "another_reader"
		}},
		{"error", func(r *chat.Request) { r.Messages[5].Parts[0].ToolResult.IsError = true }},
		{"media", func(r *chat.Request) {
			r.Messages[5].Parts[0].ToolResult.Output.Content = []corecontent.Block{{Kind: corecontent.Media, Media: attachment}}
		}},
		{"structured output", func(r *chat.Request) {
			r.Messages[5].Parts[0].ToolResult.Output.Details = json.RawMessage(`{"source":"a"}`)
		}},
		{"multipart output", func(r *chat.Request) {
			r.Messages[5].Parts[0].ToolResult.Output.Content = append(r.Messages[5].Parts[0].ToolResult.Output.Content, corecontent.Block{Kind: corecontent.Text, Text: "another part"})
		}},
		{"citation", func(r *chat.Request) {
			r.Messages[5].Parts[0].ToolResult.Output.Content[0].Citations = []corecontent.Citation{{Source: corecontent.CitationSource{Kind: corecontent.CitationSourceReference, Value: "source:a"}}}
		}},
		{"content metadata", func(r *chat.Request) {
			r.Messages[5].Parts[0].ToolResult.Output.Content[0].Metadata = modeltest.Metadata(t, map[string]bool{"native": true})
		}},
		{"part metadata", func(r *chat.Request) {
			r.Messages[5].Parts[0].Metadata = modeltest.Metadata(t, map[string]bool{"native": true})
		}},
		{"message metadata", func(r *chat.Request) {
			r.Messages[5].Metadata = modeltest.Metadata(t, map[string]bool{"native": true})
		}},
		{"native proposal", func(r *chat.Request) {
			r.Messages[4].Metadata = modeltest.Metadata(t, map[string]bool{"native": true})
		}},
		{"search evidence", func(r *chat.Request) {
			r.Messages[5].Parts[0].ToolResult.Discovery = &chat.ToolDiscoveryResult{Loaded: []string{"report"}}
		}},
		{"small output", func(r *chat.Request) {
			for _, index := range []int{3, 5} {
				r.Messages[index].Parts[0].ToolResult.Output = toolcontract.NewTextOutput("short")
			}
		}},
		{"ambiguous identity", func(r *chat.Request) {
			r.Messages[4].Parts[0].ToolCall.ID, r.Messages[5].Parts[0].ToolResult.ID = "first", "first"
		}},
		{"large reference", func(r *chat.Request) {
			id := strings.Repeat("a", minimumDuplicateBytes)
			r.Messages[2].Parts[0].ToolCall.ID, r.Messages[3].Parts[0].ToolResult.ID = id, id
		}},
		{"escaping expands reference", func(r *chat.Request) {
			id := strings.Repeat("\\", 450)
			r.Messages[2].Parts[0].ToolCall.ID, r.Messages[3].Parts[0].ToolResult.ID = id, id
			for _, index := range []int{3, 5} {
				r.Messages[index].Parts[0].ToolResult.Output = toolcontract.NewTextOutput(strings.Repeat("x", minimumDuplicateBytes))
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := duplicateRequest()
			request.Messages = request.Messages[:6]
			test.change(request)
			working := request.Clone()
			if changes, err := reduceDuplicateOutputs(working); err != nil || changes.Messages != nil || !reflect.DeepEqual(working, request) {
				t.Fatalf("protected evidence changed: %v", err)
			}
		})
	}
}

func TestDuplicateOutputReductionRejectsInvalidOrCanceledInput(t *testing.T) {
	reducer := duplicateToolOutputReducer{}
	if _, err := reducer.PrepareContext(t.Context(), interaction.ContextInvocation{}); !errors.Is(err, chat.ErrInvalidRequest) {
		t.Fatalf("invalid input: %v", err)
	}
	unpaired := duplicateRequest()
	unpaired.Messages[5].Parts[0].ToolResult.ID = "first"
	if _, err := reduceDuplicateOutputs(unpaired); !errors.Is(err, chat.ErrContextReplay) {
		t.Fatalf("unpaired result: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := reducer.PrepareContext(ctx, interaction.ContextInvocation{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled input: %v", err)
	}
}

func BenchmarkDuplicateToolOutputReduction(b *testing.B) {
	request := duplicateRequest()
	request.Messages = request.Messages[:4]
	for index := 1; index < reportRounds; index++ {
		call, result := request.Messages[2].Clone(), request.Messages[3].Clone()
		call.Parts[0].ToolCall.ID = strings.Repeat("x", index)
		result.Parts[0].ToolResult.ID = call.Parts[0].ToolCall.ID
		request.Messages = append(request.Messages, call, result)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := reduceDuplicateOutputs(request.Clone()); err != nil {
			b.Fatal(err)
		}
	}
}
