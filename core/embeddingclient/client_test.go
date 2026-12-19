package embeddingclient_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/embeddingclient"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/metering"
)

type pointerModel struct{}

func (*pointerModel) Call(context.Context, *embedding.Request) (*embedding.Response, error) {
	return nil, nil
}

func responseFor(texts []string) *embedding.Response {
	outputs := make([]*embedding.Output, len(texts))
	for i := range texts {
		outputs[i], _ = embedding.NewOutput([]float64{1, 2, 3, 4}, metadata.Map{})
	}
	response, _ := embedding.NewResponse(outputs, &embedding.ResponseMetadata{Model: "fake"})
	return response
}

func TestClientEmbedsIndependentVectors(t *testing.T) {
	var captured *embedding.Request
	var providerResponses []*embedding.Response
	model := embedding.ModelFunc(func(_ context.Context, request *embedding.Request) (*embedding.Response, error) {
		captured = request
		response := responseFor(request.Texts)
		providerResponses = append(providerResponses, response)
		return response, nil
	})
	client, err := embeddingclient.New(embeddingclient.Config{Model: model})
	if err != nil {
		t.Fatal(err)
	}

	vectors, err := client.EmbedTexts(t.Context(), []string{"a", "b"})
	if err != nil || len(vectors) != 2 || len(captured.Texts) != 2 {
		t.Fatalf("EmbedTexts() = %#v, %v", vectors, err)
	}
	vectors[0][0] = 99
	if providerResponses[0].Outputs[0].Embedding[0] == 99 {
		t.Fatal("returned vectors alias the provider response")
	}
	if vector, err := client.EmbedText(t.Context(), "one"); err != nil || len(vector) != 4 {
		t.Fatalf("EmbedText() = %#v, %v", vector, err)
	}
}

func TestClientRejectsInvalidBoundaries(t *testing.T) {
	if _, err := embeddingclient.New(embeddingclient.Config{}); !errors.Is(err, embeddingclient.ErrNilModel) {
		t.Fatalf("New(nil) error = %v, want ErrNilModel", err)
	}
	var typedNil *pointerModel
	if _, err := embeddingclient.New(embeddingclient.Config{Model: typedNil}); !errors.Is(err, embeddingclient.ErrNilModel) {
		t.Fatalf("New(typed nil) error = %v, want ErrNilModel", err)
	}

	var zeroClient embeddingclient.Client
	if _, err := zeroClient.EmbedTexts(t.Context(), []string{"text"}); !errors.Is(err, embeddingclient.ErrNilModel) {
		t.Fatalf("zero Client error = %v, want ErrNilModel", err)
	}

	nilResponse, _ := embeddingclient.New(embeddingclient.Config{Model: embedding.ModelFunc(func(context.Context, *embedding.Request) (*embedding.Response, error) {
		return nil, nil
	})})
	if vectors, err := nilResponse.EmbedTexts(t.Context(), []string{"text"}); vectors != nil || !errors.Is(err, embedding.ErrInvalidResponse) {
		t.Fatalf("absent model response lost its classification: %v, %v", vectors, err)
	}

	want := errors.New("boom")
	failed, _ := embeddingclient.New(embeddingclient.Config{Model: embedding.ModelFunc(func(context.Context, *embedding.Request) (*embedding.Response, error) {
		return nil, want
	})})
	if _, err := failed.EmbedTexts(t.Context(), []string{"text"}); !errors.Is(err, want) {
		t.Fatalf("EmbedTexts error = %v, want %v", err, want)
	}
}

func TestEmbeddingFailureTracksTheProviderCall(t *testing.T) {
	cause := errors.New("receipt sink rejected its own write")
	rejected := &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: cause}
	var calls, receipts int
	ctx := metering.NewRecorder(func(metering.Receipt) error {
		receipts++
		return rejected
	}).WithContext(t.Context())
	client, err := embeddingclient.New(embeddingclient.Config{Model: embedding.ModelFunc(func(_ context.Context, req *embedding.Request) (*embedding.Response, error) {
		calls++
		return responseFor(req.Texts), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.EmbedTexts(ctx, nil); invocation.ClassifyFailure(err) != invocation.FailureNotExecuted || calls != 0 || receipts != 0 {
		t.Errorf("invalid input: calls=%d receipts=%d error=%v", calls, receipts, err)
	}
	if _, err := client.EmbedText(ctx, "hello"); !errors.Is(err, cause) || invocation.ClassifyFailure(err) != invocation.FailureFailed || calls != 1 || receipts != 1 {
		t.Errorf("recording a completed embedding: calls=%d receipts=%d error=%v", calls, receipts, err)
	}
}

func TestClientValidatesResults(t *testing.T) {
	tests := []struct {
		name     string
		response *embedding.Response
	}{
		{name: "wrong output count", response: &embedding.Response{}},
		{name: "nil output", response: &embedding.Response{Outputs: []*embedding.Output{nil}}},
		{name: "empty vector", response: &embedding.Response{Outputs: []*embedding.Output{{}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client, _ := embeddingclient.New(embeddingclient.Config{Model: embedding.ModelFunc(func(context.Context, *embedding.Request) (*embedding.Response, error) {
				return tt.response, nil
			})})
			if _, err := client.EmbedTexts(t.Context(), []string{"text"}); err == nil {
				t.Fatal("EmbedTexts accepted an invalid output")
			}
		})
	}

	client, _ := embeddingclient.New(embeddingclient.Config{Model: embedding.ModelFunc(func(_ context.Context, request *embedding.Request) (*embedding.Response, error) {
		return responseFor(request.Texts), nil
	})})
	if _, err := client.EmbedTexts(t.Context(), []string{""}); err == nil {
		t.Fatal("EmbedTexts accepted empty text")
	}
}

func TestEmbeddingsRetainTheReportedModelAfterGeneration(t *testing.T) {
	refused := &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: errors.New("declined")}
	model := embedding.ModelFunc(func(_ context.Context, req *embedding.Request) (*embedding.Response, error) {
		result := responseFor(req.Texts)
		result.Metadata.Model = "resolved"
		result.Metadata.Usage = &embedding.Usage{InputTokens: 5}
		return result, refused
	})
	client, err := embeddingclient.New(embeddingclient.Config{Model: model, Options: embedding.Options{Model: "alias"}})
	if err != nil {
		t.Fatal(err)
	}
	var receipts []metering.Receipt
	ctx := metering.NewRecorder(func(receipt metering.Receipt) error {
		receipts = append(receipts, receipt)
		return nil
	}).WithContext(t.Context())
	if vector, err := client.EmbedText(ctx, "question"); vector != nil || !errors.Is(err, refused) || invocation.ClassifyFailure(err) != invocation.FailureUnknown {
		t.Fatalf("embedding returned %v, %v", vector, err)
	}
	if len(receipts) != 1 || receipts[0].Model != "resolved" || receipts[0].Counts != (metering.Counts{Input: metering.Reported(5), Output: metering.Reported(0)}) {
		t.Fatalf("incorrect evidence: %+v", receipts)
	}
}
