package bedrock_test

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/models/bedrock"
)

func TestEmbeddingBodyFollowsTheModelFamily(t *testing.T) {
	titan := bedrock.EmbeddingRequestOptions{Normalize: new(false)}
	titanBodies := []string{`{"dimensions":2,"inputText":"first","normalize":false}`, `{"dimensions":2,"inputText":"second","normalize":false}`}
	cohere := bedrock.EmbeddingRequestOptions{InputType: "future_type", Truncate: "MIDDLE"}
	cohereBodies := []string{`{"input_type":"future_type","output_dimension":2,"texts":["first","second"],"truncate":"MIDDLE"}`}
	for _, test := range []struct {
		model  string
		native bedrock.EmbeddingRequestOptions
		want   []string
	}{
		{"amazon.titan-embed-text-v1", titan, titanBodies},
		{"amazon.titan-embed-g1-text-02", titan, titanBodies},
		{"arn:aws:bedrock:us-east-1::foundation-model/amazon.titan-embed-text-v2:0", titan, titanBodies},
		{"cohere.embed-english-v3", cohere, cohereBodies},
		{"us.cohere.embed-v4:0", cohere, cohereBodies},
	} {
		t.Run(test.model, func(t *testing.T) {
			var bodies []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body jsontext.Value
				if err := jsonv2.UnmarshalRead(r.Body, &body); err != nil {
					t.Error(err)
				}
				if err := body.Canonicalize(); err != nil {
					t.Error(err)
				}
				bodies = append(bodies, string(body))
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"embedding":[1,2],"embeddings":{"float":[[1,2],[3,4]]}}`)
			}))
			defer server.Close()
			model, err := bedrock.NewEmbeddingModel(t.Context(), bedrock.EmbeddingModelConfig{
				Region: "us-east-1", BaseURL: server.URL, Credentials: &bedrock.Credentials{AccessKeyID: "test", SecretAccessKey: "test"},
				DefaultOptions: embedding.Options{Model: test.model, Dimensions: new(int64(2))},
			})
			if err != nil {
				t.Fatal(err)
			}
			request := &embedding.Request{Texts: []string{"first", "second"}}
			if err := request.Options.Extensions.Set(bedrock.EmbeddingRequestExtensionKey, test.native); err != nil {
				t.Fatal(err)
			}
			if _, err := model.Call(t.Context(), request); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(bodies, test.want) {
				t.Fatalf("bodies = %q, want %q", bodies, test.want)
			}
		})
	}
}

func TestEmbeddingRefusesAModelWithAnotherBody(t *testing.T) {
	model, err := bedrock.NewEmbeddingModel(t.Context(), bedrock.EmbeddingModelConfig{
		Region: "us-east-1", Credentials: &bedrock.Credentials{AccessKeyID: "test", SecretAccessKey: "test"},
		DefaultOptions: embedding.Options{Model: "amazon.nova-2-multimodal-embeddings-v1:0"},
	})
	if model != nil || err == nil {
		t.Fatalf("model = %v, error = %v", model, err)
	}
}
