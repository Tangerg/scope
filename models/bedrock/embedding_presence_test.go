package bedrock_test

import (
	"encoding/json/jsontext"
	"errors"
	"net/http"
	"testing"

	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/models/bedrock"
)

func TestEmbeddingRequiresNativeCoordinatesAndPreservesUsagePresence(t *testing.T) {
	for _, family := range []string{"titan", "cohere"} {
		for _, test := range []struct {
			name, value, usage string
			valid, known       bool
		}{
			{"null", "null", "", false, false}, {"missing_usage", "0", "", true, false}, {"zero_usage", "0", `,"inputTextTokenCount":0`, true, true},
		} {
			t.Run(family+test.name, func(t *testing.T) {
				body := `{"embedding":[` + test.value + `,1]` + test.usage + `}`
				if family == "cohere" {
					body = `{"embeddings":{"float":[[` + test.value + `,1]]}}`
				}
				model := embeddingModelWithResponse(t, family, body)
				request, err := embedding.NewRequest([]string{"text"})
				if err != nil {
					t.Fatal(err)
				}
				response, err := model.Call(t.Context(), request)
				if !test.valid {
					if !errors.Is(err, embedding.ErrInvalidResponse) {
						t.Fatalf("response=%v error=%v", response, err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if (response.Metadata.Usage != nil) != (family == "titan" && test.known) {
					t.Fatalf("usage=%v", response.Metadata.Usage)
				}
			})
		}
	}
}

func TestEmbeddingReportsInvalidNativeResponse(t *testing.T) {
	for _, family := range []string{"titan", "cohere"} {
		t.Run(family, func(t *testing.T) {
			request := &embedding.Request{Texts: []string{"text"}}
			model := embeddingModelWithResponse(t, family, `{"native":{"id":1,"id":2}}`)
			response, err := model.Call(t.Context(), request)
			if response != nil || !errors.Is(err, embedding.ErrInvalidResponse) || invocation.ClassifyFailure(err) != invocation.FailureUnknown {
				t.Fatalf("duplicate response field: response=%v, error=%v", response, err)
			}
			syntax, ok := errors.AsType[*jsontext.SyntacticError](err)
			if !errors.Is(err, jsontext.ErrDuplicateName) || !ok || syntax.JSONPointer != "/native/id" {
				t.Fatalf("lost duplicate field location: %v", err)
			}
			model = embeddingModelWithResponse(t, family, `{}`)
			if response, err := model.Call(t.Context(), request); response != nil || !errors.Is(err, embedding.ErrInvalidResponse) {
				t.Fatalf("missing embeddings: response=%v, error=%v", response, err)
			}
		})
	}
}

func embeddingModelWithResponse(t *testing.T, family, body string) *bedrock.EmbeddingModel {
	t.Helper()
	options := embedding.Options{Model: "amazon.titan-embed-text-v2:0"}
	if family == "cohere" {
		options.Model = "cohere.embed-v4:0"
		if err := options.Extensions.Set(bedrock.EmbeddingRequestExtensionKey, bedrock.EmbeddingRequestOptions{InputType: "search_document"}); err != nil {
			t.Fatal(err)
		}
	}
	server := modeltest.JSONServer(http.StatusOK, body)
	t.Cleanup(server.Close)
	model, err := bedrock.NewEmbeddingModel(t.Context(), bedrock.EmbeddingModelConfig{
		Region: "us-east-1", BaseURL: server.URL, Credentials: &bedrock.Credentials{AccessKeyID: "test", SecretAccessKey: "test"}, DefaultOptions: options,
	})
	if err != nil {
		t.Fatal(err)
	}
	return model
}
