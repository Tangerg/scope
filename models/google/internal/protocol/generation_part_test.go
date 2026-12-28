package protocol

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"testing"

	"google.golang.org/genai"

	"github.com/Tangerg/scope/core/chat"
)

func TestGenerationPartErrorIdentifiesTheResponseField(t *testing.T) {
	client := &GenerationClient{config: genai.ClientConfig{Backend: genai.BackendGeminiAPI}, invalid: chat.ErrInvalidResponse}
	frame := []byte(`{"candidates":[{"content":{"parts":[{"text":"ok"},{"text":123}]}}]}`)
	response, err := client.decode(frame)
	field, ok := errors.AsType[*jsonv2.SemanticError](err)
	if response != nil || !errors.Is(err, chat.ErrInvalidResponse) || !ok || field.JSONPointer != "/candidates/0/content/parts/1/text" {
		t.Fatalf("invalid text field: response=%v, error=%v", response, err)
	}
}

func TestGenerationDecoderRejectsEveryConflictingPartPayload(t *testing.T) {
	payloads := []string{
		`"text":""`,
		`"inlineData":{"mimeType":"image/png","data":"aW1hZ2U="}`,
		`"fileData":{"mimeType":"image/png","fileUri":"gs://bucket/image"}`,
		`"functionCall":{"name":"lookup"}`,
		`"functionResponse":{"name":"lookup"}`,
		`"toolCall":{"id":"server"}`,
		`"toolResponse":{"id":"server"}`,
		`"executableCode":{"code":"pass"}`,
		`"codeExecutionResult":{"output":"result"}`,
	}
	for _, backend := range []genai.Backend{genai.BackendGeminiAPI, genai.BackendVertexAI} {
		client := &GenerationClient{config: genai.ClientConfig{Backend: backend}, invalid: chat.ErrInvalidResponse}
		decode := func(part string) error {
			_, err := client.decode([]byte(`{"candidates":[{"content":{"parts":[{` + part + `}]},"finishReason":"STOP"}]}`))
			return err
		}
		for left, first := range payloads {
			if err := decode(first); err != nil {
				t.Errorf("decode() of a part with %s = %v, want nil", first, err)
			}
			for _, second := range payloads[left+1:] {
				if err := decode(first + "," + second); !errors.Is(err, chat.ErrInvalidResponse) {
					t.Errorf("decode() of a part with %s and %s = %v, want %v", first, second, err, chat.ErrInvalidResponse)
				}
			}
		}
	}
}

func TestGenerationPartMetadataIsOrthogonalToData(t *testing.T) {
	client := &GenerationClient{config: genai.ClientConfig{Backend: genai.BackendGeminiAPI}, invalid: chat.ErrInvalidResponse}
	for _, part := range []string{
		`{"text":"visible","thought":true,"thoughtSignature":"c2lnbmVk","speechMetadata":{"speaker":"A"},"partMetadata":{"id":9007199254740993}}`,
		`{"thoughtSignature":"c2lnbmVk"}`,
		`{"toolCall":{},"thought":true,"thoughtSignature":"c2lnbmVk"}`,
		`{"text":null,"inlineData":{"mimeType":"image/png","data":"aW1hZ2U="}}`,
	} {
		t.Run(part, func(t *testing.T) {
			frame := `{"candidates":[{"content":{"parts":[` + part + `]},"finishReason":"STOP"}]}`
			if _, err := client.decode([]byte(frame)); err != nil {
				t.Fatal(err)
			}
		})
	}
}
