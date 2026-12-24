package bedrock_test

import (
	jsonv2 "encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/models/bedrock"
)

func TestChatSendsModelFieldsBesideCoreOptions(t *testing.T) {
	for _, nativeJSON := range []string{
		`{"top_k":200}`,
		`{"thinking":{"type":"enabled","budget_tokens":1024}}`,
		`{"reasoning_config":{"type":"enabled","budget_tokens":1024}}`,
		`{"reasoningConfig":{"type":"disabled"}}`,
		`{"provider_data":{"temperature":0.9,"output_config":{"effort":"opaque"},"reasoningConfig":{"maxReasoningEffort":"opaque"}},"native_number":9007199254740993}`,
		`{"output_config":{"native_control":true}}`,
	} {
		t.Run(nativeJSON, func(t *testing.T) {
			type wireRequest struct {
				InferenceConfig struct {
					Temperature   float64  `json:"temperature"`
					TopP          float64  `json:"topP"`
					MaxTokens     int64    `json:"maxTokens"`
					StopSequences []string `json:"stopSequences"`
				} `json:"inferenceConfig"`
				AdditionalModelRequestFields metadata.Map `json:"additionalModelRequestFields"`
			}
			captured := make(chan wireRequest, 1)
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				var body wireRequest
				if err := jsonv2.UnmarshalRead(request.Body, &body); err != nil {
					t.Error(err)
					http.Error(writer, "invalid request", http.StatusBadRequest)
					return
				}
				captured <- body
				writer.Header().Set("Content-Type", bedrockEventStreamContentType)
				writeBedrockEvent(writer, "messageStart", []byte(`{"role":"assistant"}`))
				writeBedrockEvent(writer, "contentBlockDelta", []byte(`{"contentBlockIndex":0,"delta":{"text":"answer"}}`))
				writeBedrockEvent(writer, "contentBlockStop", []byte(`{"contentBlockIndex":0}`))
				writeBedrockEvent(writer, "messageStop", []byte(`{"stopReason":"end_turn"}`))
			}))
			t.Cleanup(server.Close)
			request := newBedrockBehaviorRequest(t)
			request.Options = corechat.Options{Temperature: new(0.25), TopP: new(0.75), MaxOutputTokens: new(int64(64)), Stop: []string{"END"}}
			var native metadata.Map
			if err := jsonv2.Unmarshal([]byte(nativeJSON), &native); err != nil {
				t.Fatal(err)
			}
			if err := request.Options.Extensions.Set(bedrock.RequestExtensionKey, bedrock.ChatRequestOptions{AdditionalModelRequestFields: native}); err != nil {
				t.Fatal(err)
			}
			if _, err := newBedrockBehaviorChat(t, server.URL).Call(t.Context(), request); err != nil {
				t.Fatal(err)
			}
			body := <-captured
			inference := body.InferenceConfig
			if inference.Temperature != 0.25 || inference.TopP != 0.75 || inference.MaxTokens != 64 || !reflect.DeepEqual(inference.StopSequences, []string{"END"}) {
				t.Fatalf("Core inference projection=%+v", inference)
			}
			got, err := body.AdditionalModelRequestFields.Values()
			if err != nil {
				t.Fatal(err)
			}
			want, err := native.Values()
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("native fields=%v, want %v", got, want)
			}
		})
	}
}
