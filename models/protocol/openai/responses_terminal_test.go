package openai_test

import (
	"bytes"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/openai/openai-go/v4/responses"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/modeltest"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

func TestResponsesTerminalStatesMatchAcrossCallAndStream(t *testing.T) {
	tests := []struct {
		name, status, detail, output string
		want                         chat.FinishReason
		wantError                    string
	}{
		{name: "completed", status: "completed", want: chat.FinishReasonStop},
		{name: "length", status: "incomplete", detail: `"incomplete_details":{"reason":"max_output_tokens"},`, want: chat.FinishReasonLength},
		{name: "filtered", status: "incomplete", detail: `"incomplete_details":{"reason":"content_filter"},`, want: chat.FinishReasonContentFilter},
		{name: "unknown incomplete reason", status: "incomplete", detail: `"incomplete_details":{"reason":"unknown"},`, want: chat.FinishReasonOther},
		{name: "partial tool call", status: "incomplete", detail: `"incomplete_details":{"reason":"max_output_tokens"},`, output: `{"type":"function_call","id":"fc_1","call_id":"call_1","name":"lookup","arguments":"{"}`, want: chat.FinishReasonLength},
		{name: "refusal and tool call", status: "completed", output: `{"type":"function_call","id":"fc_1","call_id":"call_1","name":"lookup","arguments":"{}"},{"type":"message","id":"refusal-1","role":"assistant","content":[{"type":"refusal","refusal":"declined"}]}`, want: chat.FinishReasonRefusal},
		{name: "failed", status: "failed", detail: `"error":{"code":"server_error","message":"generation failed"},`, wantError: "invocation: failed: http response: status 200: openai: responses: failed: server_error: generation failed"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body := fmt.Sprintf(`{"id":"resp_terminal","model":"gpt-5","created_at":1700000000,"provider_detail":{"job_id":"job-1","sequence":9007199254740993},"status":%q,%s"output":[%s],"usage":{"input_tokens":7,"output_tokens":3}}`, test.status, test.detail, test.output)
			request, err := chat.NewRequest(chat.NewUserMessage(chat.NewTextPart("hello")))
			if err != nil {
				t.Fatal(err)
			}
			event := "response." + test.status
			var events []modeltest.SSEEvent
			if test.name == "refusal and tool call" {
				item := `{"type":"function_call","id":"fc_1","call_id":"call_1","name":"lookup","arguments":"{}"}`
				events = append(events, responsesToolAdded(0, item), responsesToolDone(item), modeltest.SSEEvent{Event: "response.refusal.delta", Data: `{"type":"response.refusal.delta","item_id":"refusal-1","output_index":1,"content_index":0,"delta":"declined"}`})
			}
			events = append(events, modeltest.SSEEvent{Event: event, Data: fmt.Sprintf(`{"type":%q,"response":%s}`, event, body)})
			server := modeltest.SSEServer(events)
			t.Cleanup(server.Close)
			response, callErr := newResponsesModel(t, server.URL, "gpt-5").Call(t.Context(), request)
			streamServer := modeltest.SSEServer(events)
			t.Cleanup(streamServer.Close)
			var terminal *chat.ResponseDelta
			var streamErr error
			for delta, err := range newResponsesModel(t, streamServer.URL, "gpt-5").Stream(t.Context(), request) {
				if err != nil {
					streamErr = err
					break
				}
				terminal = delta
			}
			if test.wantError != "" {
				if callErr == nil || callErr.Error() != test.wantError || streamErr == nil || streamErr.Error() != test.wantError {
					t.Fatalf("Call error = %v, Stream error = %v; want %q", callErr, streamErr, test.wantError)
				}
				if response != nil || terminal != nil {
					t.Fatal("failed response exposed a successful result")
				}
				for _, err := range []error{callErr, streamErr} {
					if invocation.ClassifyFailure(err) != invocation.FailureFailed {
						t.Fatalf("native failure lost execution evidence: %v", err)
					}
				}
				return
			}
			if callErr != nil || streamErr != nil {
				t.Fatalf("Call error = %v, Stream error = %v", callErr, streamErr)
			}
			if terminal == nil {
				t.Fatal("stream omitted terminal response")
			}
			if response.FinishReason != test.want || terminal.FinishReason != test.want {
				t.Fatalf("Call finish = %q, Stream finish = %q; want %q", response.FinishReason, terminal.FinishReason, test.want)
			}
			wantNative, err := jsontext.AppendFormat(nil, []byte(body), jsontext.ReorderRawObjects(true))
			if err != nil {
				t.Fatal(err)
			}
			for _, metadata := range []*chat.ResponseMetadata{response.Metadata, terminal.Metadata} {
				if metadata.ID != "resp_terminal" || metadata.Model != "gpt-5" || metadata.CreatedAt.Unix() != 1700000000 || metadata.Usage.InputTokens != 7 || metadata.Usage.OutputTokens != 3 {
					t.Fatalf("terminal identity = %q/%q at %v, usage = %+v", metadata.ID, metadata.Model, metadata.CreatedAt, metadata.Usage)
				}
				native, found, decodeErr := metadata.Extra.Decode[any](openaiprotocol.ResponsesResponseExtensionKey)
				if decodeErr != nil || !found {
					t.Fatalf("native response: found = %v, error = %v", found, decodeErr)
				}
				got, encodeErr := jsonv2.Marshal(native, jsonv2.Deterministic(true))
				if encodeErr != nil || !bytes.Equal(got, wantNative) {
					t.Fatalf("native response lost wire data: got %s, want %s, error = %v", got, wantNative, encodeErr)
				}
			}
		})
	}
}

func TestResponsesCallRejectsNonSuccessfulStates(t *testing.T) {
	for _, status := range []string{"queued", "in_progress", "", "unknown", string(responses.ResponseStatusCancelled)} {
		t.Run(status, func(t *testing.T) {
			server := modeltest.SSEServer([]modeltest.SSEEvent{{Event: "response.created", Data: fmt.Sprintf(`{"type":"response.created","response":{"status":%q,"output":[]}}`, status)}})
			t.Cleanup(server.Close)
			request, err := chat.NewRequest(chat.NewUserMessage(chat.NewTextPart("hello")))
			if err != nil {
				t.Fatal(err)
			}
			response, err := newResponsesModel(t, server.URL, "gpt-5").Call(t.Context(), request)
			if err == nil || response != nil {
				t.Fatalf("Call = %v, %v; want failure", response, err)
			}
			if status != string(responses.ResponseStatusCancelled) && !errors.Is(err, chat.ErrInvalidResponse) {
				t.Fatalf("error = %v, want ErrInvalidResponse", err)
			}
		})
	}
}

func TestResponsesStreamRejectsErrorAndPrematureEOF(t *testing.T) {
	for _, test := range []struct {
		name      string
		events    []modeltest.SSEEvent
		kind      invocation.FailureKind
		wantError string
	}{
		{name: "empty EOF", kind: invocation.FailureUnknown, wantError: "stream ended without a terminal response"},
		{name: "partial EOF", events: []modeltest.SSEEvent{{Event: "response.output_text.delta", Data: `{"type":"response.output_text.delta","item_id":"message-1","output_index":0,"content_index":0,"delta":"partial"}`}}, kind: invocation.FailureUnknown, wantError: "stream ended without a terminal response"},
		{name: "error event", events: []modeltest.SSEEvent{{Event: "error", Data: `{"type":"error","code":"server_error","message":"generation failed"}`}}, kind: invocation.FailureFailed, wantError: "server_error: generation failed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := modeltest.SSEServer(test.events)
			t.Cleanup(server.Close)
			request, err := chat.NewRequest(chat.NewUserMessage(chat.NewTextPart("hello")))
			if err != nil {
				t.Fatal(err)
			}
			var got error
			for _, err := range newResponsesModel(t, server.URL, "gpt-5").Stream(t.Context(), request) {
				if err != nil {
					got = err
				}
			}
			if got == nil || !strings.Contains(got.Error(), test.wantError) {
				t.Fatalf("error = %v, want %q", got, test.wantError)
			}
			response, callErr := newResponsesModel(t, server.URL, "gpt-5").Call(t.Context(), request)
			if response != nil || callErr == nil || callErr.Error() != got.Error() {
				t.Fatalf("Call = %v, %v; want nil, %v", response, callErr, got)
			}
			if errors.Is(got, chat.ErrInvalidResponse) != (test.kind == invocation.FailureUnknown) || invocation.ClassifyFailure(got) != test.kind {
				t.Fatalf("error = %v, want the outcome %s", got, test.kind)
			}
		})
	}
}
