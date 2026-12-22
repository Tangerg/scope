package protocol

import (
	"bytes"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"google.golang.org/genai"

	corechat "github.com/Tangerg/scope/core/chat"
)

func TestProtocolRejectsInvalidReplayState(t *testing.T) {
	for _, state := range []string{`{}`, `{"thought":null}`, `{"signedReasoning":false}`, `{"thought":true,"unknown":1}`,
		`{"thought":true}`, `{"thought":false}`, `{"thoughtSignature":"c2lnbmF0dXJl"}`, `{"thought":null,"signedReasoning":true}`} {
		t.Run(state, func(t *testing.T) {
			part := corechat.NewReasoningPart("reason", []byte("signature"))
			if err := part.Metadata.Set("google/part_state", json.RawMessage(state)); err != nil {
				t.Fatal(err)
			}
			if _, err := mapProtocolAssistantParts("google", []corechat.Part{part}); err == nil {
				t.Fatal("invalid native replay state was accepted")
			}
		})
	}
}

func TestProtocolRejectsSignedReasoningStateOnOtherParts(t *testing.T) {
	part := corechat.NewTextPart("answer")
	if err := part.Metadata.Set("google/part_state", json.RawMessage(`{"signedReasoning":true}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := mapProtocolAssistantParts("google", []corechat.Part{part}); err == nil {
		t.Fatal("a text part claimed a reasoning signature")
	}
}

func TestProtocolReplayUsesCurrentCoreTextKind(t *testing.T) {
	for _, provider := range []string{"google", "vertexai"} {
		for _, thought := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/thought=%t", provider, thought), func(t *testing.T) {
				response, err := aggregateProtocolResponse(t, provider, &genai.GenerateContentResponse{Candidates: []*genai.Candidate{{
					Content:      &genai.Content{Parts: []*genai.Part{{Text: "text", Thought: thought, PartMetadata: map[string]any{"native": 7}}}},
					FinishReason: genai.FinishReasonStop,
				}}})
				if err != nil {
					t.Fatal(err)
				}
				message := response.Message.Clone()
				message.Parts[0].Kind = corechat.PartReasoning
				if thought {
					message.Parts[0].Kind = corechat.PartText
				}
				if err = message.Validate(); err != nil {
					t.Fatal(err)
				}
				encoded, err := jsonv2.Marshal(message)
				if err != nil {
					t.Fatal(err)
				}
				if err = jsonv2.Unmarshal(encoded, &message); err != nil {
					t.Fatal(err)
				}
				wire, err := mapProtocolAssistantParts(provider, message.Parts)
				if err != nil {
					t.Fatal(err)
				}
				if len(wire) != 1 || wire[0].Thought == thought || wire[0].Text != "text" || !reflect.DeepEqual(wire[0].PartMetadata, map[string]any{"native": json.Number("7")}) {
					t.Fatalf("native text classification ignored the current Core kind: %#v", wire)
				}
			})
		}
	}
}

func TestProtocolReplayKeepsSignedReasoningWhenTextIsCleared(t *testing.T) {
	response, err := aggregateProtocolResponse(t, "google", &genai.GenerateContentResponse{Candidates: []*genai.Candidate{{
		Content:      &genai.Content{Parts: []*genai.Part{{Text: "reason", Thought: true, ThoughtSignature: []byte("signature")}}},
		FinishReason: genai.FinishReasonStop,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	part := response.Message.Parts[0].Clone()
	part.Text = ""
	wire, err := mapProtocolAssistantParts("google", []corechat.Part{part})
	if err != nil {
		t.Fatal(err)
	}
	if len(wire) != 1 || wire[0].Text != "" || !wire[0].Thought || !bytes.Equal(wire[0].ThoughtSignature, []byte("signature")) {
		t.Fatalf("cleared reasoning replay changed its native fields: %#v", wire)
	}
}

func TestProtocolMetadataUsesEndpointNamespace(t *testing.T) {
	mapped, err := aggregateProtocolResponse(t, "vertexai", &genai.GenerateContentResponse{
		ResponseID: "response-1",
		Candidates: []*genai.Candidate{{
			Index:        0,
			Content:      &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{Text: "done", PartMetadata: map[string]any{"native": true}}}},
			FinishReason: genai.FinishReasonStop,
		}},
	})
	if err != nil {
		t.Fatalf("mapResponse: %v", err)
	}
	if !mapped.Metadata.Extra.Has("vertexai/response") {
		t.Fatal("response metadata does not use the endpoint namespace")
	}
	if mapped.Metadata.Extra.Has(ResponseExtensionKey) {
		t.Fatal("response metadata leaked the Google provider namespace")
	}
	if !mapped.Message.Parts[0].Metadata.Has("vertexai/part_state") {
		t.Fatal("part metadata does not use the endpoint namespace")
	}
}

func TestNativePartRoundTripPreservesThoughtSignaturePosition(t *testing.T) {
	tests := []struct {
		name string
		part *genai.Part
		kind corechat.PartKind
	}{
		{
			name: "function call",
			part: &genai.Part{
				FunctionCall:     &genai.FunctionCall{Name: "lookup", Args: map[string]any{"id": float64(7)}},
				ThoughtSignature: []byte("signed-tool-state"),
			},
			kind: corechat.PartToolCall,
		},
		{
			name: "answer text",
			part: &genai.Part{
				Text:             "answer",
				ThoughtSignature: []byte("signed-answer-state"),
			},
			kind: corechat.PartText,
		},
		{
			name: "empty text signature",
			part: &genai.Part{ThoughtSignature: []byte("signed-empty-state")},
			kind: corechat.PartReasoning,
		},
		{
			name: "inline media",
			part: &genai.Part{InlineData: &genai.Blob{MIMEType: "image/png", Data: []byte("image")}, ThoughtSignature: []byte("signed-image")},
			kind: corechat.PartMedia,
		},
		{
			name: "media URI",
			part: &genai.Part{FileData: &genai.FileData{MIMEType: "image/png", FileURI: "https://example.com/image.png"}, ThoughtSignature: []byte("signed-image")},
			kind: corechat.PartMedia,
		},
		{
			name: "thinking function call",
			part: &genai.Part{FunctionCall: &genai.FunctionCall{Name: "lookup", Args: map[string]any{"id": float64(7)}}, Thought: true, ThoughtSignature: []byte("thinking-tool")},
			kind: corechat.PartToolCall,
		},
		{
			name: "thinking inline media",
			part: &genai.Part{InlineData: &genai.Blob{MIMEType: "image/png", Data: []byte("image")}, Thought: true, ThoughtSignature: []byte("thinking-image")},
			kind: corechat.PartMedia,
		},
		{
			name: "thinking media URI",
			part: &genai.Part{FileData: &genai.FileData{MIMEType: "image/png", FileURI: "https://example.com/image.png"}, Thought: true, ThoughtSignature: []byte("thinking-image")},
			kind: corechat.PartMedia,
		},
		{
			name: "empty thought signature",
			part: &genai.Part{Thought: true, ThoughtSignature: []byte("thinking-empty")},
			kind: corechat.PartReasoning,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			response, err := aggregateProtocolResponse(t, "google", &genai.GenerateContentResponse{Candidates: []*genai.Candidate{{
				Content: &genai.Content{Parts: []*genai.Part{tt.part}}, FinishReason: genai.FinishReasonStop,
			}}})
			if err != nil {
				t.Fatalf("map response part: %v", err)
			}
			if response.Message == nil || len(response.Message.Parts) != 1 {
				t.Fatalf("message = %#v", response.Message)
			}
			corePart := response.Message.Parts[0]
			if corePart.Kind != tt.kind {
				t.Fatalf("Core kind = %q, want %q", corePart.Kind, tt.kind)
			}

			replayed, err := mapProtocolAssistantParts("google", []corechat.Part{corePart})
			if err != nil {
				t.Fatalf("map request part: %v", err)
			}
			if len(replayed) != 1 {
				t.Fatalf("replayed parts = %d, want 1", len(replayed))
			}
			if !bytes.Equal(replayed[0].ThoughtSignature, tt.part.ThoughtSignature) {
				t.Fatalf("thought signature = %q, want %q", replayed[0].ThoughtSignature, tt.part.ThoughtSignature)
			}
			if (replayed[0].FunctionCall == nil) != (tt.part.FunctionCall == nil) || replayed[0].Text != tt.part.Text || replayed[0].Thought != tt.part.Thought {
				t.Fatalf("replayed part = %#v, want %#v", replayed[0], tt.part)
			}
			if !reflect.DeepEqual(replayed[0].InlineData, tt.part.InlineData) || !reflect.DeepEqual(replayed[0].FileData, tt.part.FileData) {
				t.Fatalf("replayed media = %#v, want %#v", replayed[0], tt.part)
			}
		})
	}
}

func TestProtocolToolChoiceUsesOneCoreSurface(t *testing.T) {
	config := &genai.GenerateContentConfig{}
	choice := &corechat.ToolChoice{
		Mode: corechat.ToolChoiceNamed, Name: "lookup", Parallelism: corechat.ToolParallelismAllow,
	}
	if err := mapProtocolToolChoice(choice, config); err != nil {
		t.Fatal(err)
	}
	functionCalling := config.ToolConfig.FunctionCallingConfig
	if functionCalling.Mode != genai.FunctionCallingConfigModeAny || len(functionCalling.AllowedFunctionNames) != 1 || functionCalling.AllowedFunctionNames[0] != "lookup" {
		t.Fatalf("function calling config = %#v", functionCalling)
	}
	choice.Parallelism = corechat.ToolParallelismSingle
	if err := mapProtocolToolChoice(choice, &genai.GenerateContentConfig{}); err == nil {
		t.Fatal("single parallelism was silently ignored")
	}
}

func TestProtocolMapsCitationMetadata(t *testing.T) {
	response, err := aggregateProtocolResponse(t, "google", &genai.GenerateContentResponse{
		Candidates: []*genai.Candidate{{
			Content:      &genai.Content{Parts: []*genai.Part{{Text: "Grounded answer."}}},
			FinishReason: genai.FinishReasonStop,
			CitationMetadata: &genai.CitationMetadata{Citations: []*genai.Citation{{
				URI: "https://example.com/source", Title: "Source",
			}}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	citations := response.Message.Parts[0].Citations
	if len(citations) != 1 || citations[0].Source.Value != "https://example.com/source" || citations[0].Title != "Source" {
		t.Fatalf("citations = %#v", citations)
	}
}

func TestProtocolCitationAttachmentUsesCoreContent(t *testing.T) {
	for _, content := range []*genai.Content{nil, {Parts: []*genai.Part{{Text: "reasoning", Thought: true}}}} {
		response, err := aggregateProtocolResponse(t, "google", &genai.GenerateContentResponse{Candidates: []*genai.Candidate{{
			Content: content, FinishReason: genai.FinishReasonStop,
			CitationMetadata: &genai.CitationMetadata{Citations: []*genai.Citation{{URI: "https://example.com/source"}}},
		}}})
		if response != nil || !errors.Is(err, corechat.ErrInvalidResponse) {
			t.Fatalf("citation without visible text completed: response = %#v, error = %v", response, err)
		}
	}
}

func TestProtocolToolCompletionPreservesProviderOutcome(t *testing.T) {
	for _, tc := range []struct {
		reason genai.FinishReason
		want   corechat.FinishReason
	}{
		{genai.FinishReasonStop, corechat.FinishReasonToolCalls},
		{genai.FinishReasonMaxTokens, corechat.FinishReasonLength},
		{genai.FinishReasonSafety, corechat.FinishReasonContentFilter},
		{genai.FinishReasonMalformedFunctionCall, corechat.FinishReasonOther},
		{genai.FinishReasonUnexpectedToolCall, corechat.FinishReasonOther},
	} {
		t.Run(string(tc.reason), func(t *testing.T) {
			content := &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{Name: "inspect", Args: map[string]any{}}}}}
			response, err := aggregateProtocolResponse(t, "google", &genai.GenerateContentResponse{Candidates: []*genai.Candidate{{Content: content, FinishReason: tc.reason}}})
			if err != nil {
				t.Fatal(err)
			}
			if response.FinishReason != tc.want {
				t.Fatalf("Call finish = %s, want %s", response.FinishReason, tc.want)
			}
			mapper := newProtocolResponseMapper("google")
			first, err := mapper.mapDelta("gemini", withNativeDocument(t, &genai.GenerateContentResponse{Candidates: []*genai.Candidate{{Content: content}}}))
			if err != nil {
				t.Fatal(err)
			}
			if first.FinishReason != "" {
				t.Fatal("unfinished tool chunk received a finish reason")
			}
			terminal, err := mapper.mapDelta("gemini", withNativeDocument(t, &genai.GenerateContentResponse{Candidates: []*genai.Candidate{{FinishReason: tc.reason}}}))
			if err != nil {
				t.Fatal(err)
			}
			terminal, err = mapper.complete(terminal)
			if err != nil {
				t.Fatal(err)
			}
			var accumulator corechat.ResponseAccumulator
			for _, delta := range []*corechat.ResponseDelta{first, terminal} {
				if addErr := accumulator.Add(delta); addErr != nil {
					t.Fatal(addErr)
				}
			}
			streamed, err := accumulator.Response()
			if err != nil {
				t.Fatal(err)
			}
			if streamed.FinishReason != tc.want {
				t.Fatalf("Stream finish = %s, want %s", streamed.FinishReason, tc.want)
			}
			for _, complete := range []*corechat.Response{response, streamed} {
				if native := complete.Metadata.NativeFinishReason; native != string(tc.reason) {
					t.Fatalf("native reason = %s, want %s", native, tc.reason)
				}
			}
		})
	}
}

func TestRepeatedStreamTextReplaysCurrentCoreContent(t *testing.T) {
	for _, provider := range []string{"google", "vertexai"} {
		for _, reasoning := range []bool{false, true} {
			var accumulator corechat.ResponseAccumulator
			mapper := newProtocolResponseMapper(provider)
			for range 3 {
				delta, err := mapper.mapDelta("gemini", withNativeDocument(t, &genai.GenerateContentResponse{Candidates: []*genai.Candidate{{Content: &genai.Content{Parts: []*genai.Part{{Text: "ha", Thought: reasoning}}}}}}))
				if err != nil {
					t.Fatal(err)
				}
				if err := accumulator.Add(delta); err != nil {
					t.Fatal(err)
				}
			}
			terminal, err := mapper.mapDelta("gemini", withNativeDocument(t, &genai.GenerateContentResponse{Candidates: []*genai.Candidate{{FinishReason: genai.FinishReasonStop}}}))
			if err != nil {
				t.Fatal(err)
			}
			terminal, err = mapper.complete(terminal)
			if err != nil {
				t.Fatal(err)
			}
			if addErr := accumulator.Add(terminal); addErr != nil {
				t.Fatal(addErr)
			}
			response, err := accumulator.Response()
			if err != nil {
				t.Fatal(err)
			}
			replay, err := mapProtocolAssistantParts(provider, response.Message.Parts)
			if err != nil {
				t.Fatal(err)
			}
			var text string
			for _, part := range replay {
				text += part.Text
			}
			if text != "hahaha" {
				t.Fatalf("replayed %q", text)
			}
		}
	}
}

func TestReplayUsesCurrentCoreContentAfterHistoryRoundTrip(t *testing.T) {
	for _, provider := range []string{"google", "vertexai"} {
		t.Run(provider, func(t *testing.T) {
			response, err := aggregateProtocolResponse(t, provider, &genai.GenerateContentResponse{Candidates: []*genai.Candidate{{
				Content: &genai.Content{Parts: []*genai.Part{
					{Text: "old", ThoughtSignature: []byte("signature")},
					{FunctionCall: &genai.FunctionCall{Name: "lookup", Args: map[string]any{"id": 1}}, ThoughtSignature: []byte("tool-signature")},
				}}, FinishReason: genai.FinishReasonStop,
			}}})
			if err != nil {
				t.Fatal(err)
			}
			data, err := jsonv2.Marshal(response.Message)
			if err != nil {
				t.Fatal(err)
			}
			var restored corechat.Message
			if decodeErr := jsonv2.Unmarshal(data, &restored); decodeErr != nil {
				t.Fatal(decodeErr)
			}
			restored.Parts[0].Text = "current"
			restored.Parts[1].ToolCall.Arguments = `{"id":2}`
			wire, err := mapProtocolAssistantParts(provider, restored.Parts)
			if err != nil {
				t.Fatal(err)
			}
			if len(wire) != 2 || wire[0].Text != "current" || !bytes.Equal(wire[0].ThoughtSignature, []byte("signature")) {
				t.Fatalf("replayed text: %#v", wire)
			}
			arguments, err := jsonv2.Marshal(wire[1].FunctionCall.Args)
			if err != nil {
				t.Fatal(err)
			}
			if string(arguments) != `{"id":2}` || !bytes.Equal(wire[1].ThoughtSignature, []byte("tool-signature")) {
				t.Fatalf("replayed arguments = %s", arguments)
			}
		})
	}
}

// withNativeDocument gives an SDK value the document its client would have
// decoded it from.
func withNativeDocument(t *testing.T, response *genai.GenerateContentResponse) *genai.GenerateContentResponse {
	t.Helper()
	document, err := jsonv2.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	response.SDKHTTPResponse = &genai.HTTPResponse{Body: string(document)}
	return response
}

func aggregateProtocolResponse(t *testing.T, provider string, response *genai.GenerateContentResponse) (*corechat.Response, error) {
	t.Helper()
	mapper := newProtocolResponseMapper(provider)
	delta, err := mapper.mapDelta("gemini", withNativeDocument(t, response))
	if err != nil {
		return nil, err
	}
	delta, err = mapper.complete(delta)
	if err != nil {
		return nil, err
	}
	var accumulator corechat.ResponseAccumulator
	if err := accumulator.Add(delta); err != nil {
		return nil, err
	}
	return accumulator.Response()
}

func TestReasoningSignaturesRemainWithTheirIssuingProvider(t *testing.T) {
	for _, source := range []string{"google", "vertexai"} {
		response, err := aggregateProtocolResponse(t, source, &genai.GenerateContentResponse{Candidates: []*genai.Candidate{{
			Content:      &genai.Content{Parts: []*genai.Part{{Text: "visible reasoning", Thought: true, ThoughtSignature: []byte("native-signature")}}},
			FinishReason: genai.FinishReasonStop,
		}}})
		if err != nil {
			t.Fatal(err)
		}
		for _, target := range []string{"google", "vertexai"} {
			t.Run(source+"/"+target, func(t *testing.T) {
				parts, err := mapProtocolAssistantParts(target, response.Message.Parts)
				if err != nil {
					t.Fatal(err)
				}
				if len(parts) != 1 || parts[0].Text != "visible reasoning" || !parts[0].Thought {
					t.Fatalf("visible reasoning = %+v", parts)
				}
				wantSignature := []byte(nil)
				if source == target {
					wantSignature = []byte("native-signature")
				}
				if !bytes.Equal(parts[0].ThoughtSignature, wantSignature) {
					t.Fatalf("signature = %q, want %q", parts[0].ThoughtSignature, wantSignature)
				}
			})
		}
	}
	for _, text := range []string{"", "portable thought"} {
		part := corechat.NewReasoningPart(text, []byte("foreign-state"))
		if err := part.Metadata.Set("anthropic/reasoning_provider", "anthropic"); err != nil {
			t.Fatal(err)
		}
		parts, err := mapProtocolAssistantParts("google", []corechat.Part{part})
		if err != nil {
			t.Fatal(err)
		}
		if text == "" {
			if len(parts) != 0 {
				t.Fatalf("opaque foreign part survived: %+v", parts)
			}
		} else if len(parts) != 1 || parts[0].Text != text || len(parts[0].ThoughtSignature) != 0 {
			t.Fatalf("foreign replay = %+v", parts)
		}
	}
}
