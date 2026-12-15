package protocol

import (
	"bytes"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/invocation"
	corevector "github.com/Tangerg/scope/core/vector"
	"github.com/Tangerg/scope/httpguard"
)

// The SDK converts response JSON through scalar DTOs, losing field presence.
// Keep its authentication and request projection while validating the native
// response before that conversion. Read errors occur outside its retry loop.
type nativeResponseTransport struct {
	failure          *httpguard.ResponseError
	next             http.RoundTripper
	embedding        *nativeEmbeddingResponse
	embeddingRequest *embeddingRequest
}

func (n *nativeResponseTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if n.embeddingRequest != nil && n.embeddingRequest.projectionErr != nil {
		err := n.embeddingRequest.projectionErr
		if request.Body != nil {
			err = errors.Join(err, request.Body.Close())
		}
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	if n.embeddingRequest != nil {
		n.embeddingRequest.dispatched = true
	}
	path := request.URL.Path
	boundedJSON := strings.HasSuffix(path, ":batchEmbedContents") || strings.HasSuffix(path, ":embedContent") || strings.HasSuffix(path, ":predict") || strings.HasSuffix(path, ":countTokens")
	next := n.next.RoundTrip
	if boundedJSON {
		next = func(request *http.Request) (*http.Response, error) {
			return httpguard.ResponseBodyLimit(httpguard.DefaultMaxJSONResponseBytes).Apply(request, n.next.RoundTrip)
		}
	}
	n.failure = nil
	response, err := next(request)
	if err != nil {
		return response, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err}
	}
	if response == nil {
		return nil, errors.New("google: transport returned no response")
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		n.failure = httpguard.NewResponseError(response.StatusCode, response.Header)
		return response, nil
	}
	if boundedJSON {
		if response.Body == nil {
			if response.ContentLength > 0 && request.Method != http.MethodHead {
				return response, nil
			}
			response.Body = http.NoBody
		}
		response.Body = &nativeResponseBody{source: response.Body, tokenCount: strings.HasSuffix(path, ":countTokens"), embedding: n.embedding}
	}
	return response, nil
}

func (n *nativeResponseTransport) responseError(cause error) error {
	if n.failure != nil {
		return fmt.Errorf("%w: %w", n.failure, cause)
	}
	return wrapError(cause)
}

type nativeResponseBody struct {
	tokenCount bool
	source     io.ReadCloser
	read       bool
	reader     *bytes.Reader
	err        error
	embedding  *nativeEmbeddingResponse
}

func (n *nativeResponseBody) Read(buffer []byte) (int, error) {
	if !n.read {
		n.read = true
		var raw []byte
		raw, n.err = io.ReadAll(n.source)
		if n.err == nil {
			n.err = n.validate(raw)
		}
		n.reader = bytes.NewReader(raw)
	}
	if n.err != nil {
		return 0, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: n.err}
	}
	return n.reader.Read(buffer)
}

func (n *nativeResponseBody) Close() error { return n.source.Close() }

func (n *nativeResponseBody) validate(raw []byte) error {
	if n.tokenCount {
		var response struct {
			TotalTokens *int32 `json:"totalTokens"`
		}
		if err := jsonv2.Unmarshal(raw, &response); err != nil {
			return fmt.Errorf("google: decode countTokens response: %w", err)
		}
		if response.TotalTokens == nil || *response.TotalTokens < 0 {
			return errors.New("google: countTokens response requires nonnegative totalTokens")
		}
		return nil
	}

	response := n.embedding
	if response == nil {
		response = &nativeEmbeddingResponse{}
	}
	return response.decode(raw)
}

type nativeEmbeddingResponse struct {
	Raw                    json.RawMessage
	Embeddings             []*nativeEmbeddingResult
	BillableCharacterCount json.RawMessage
}

type nativeEmbeddingResult struct {
	Values     corevector.Coordinates[float64]
	TokenCount json.RawMessage
	Truncated  json.RawMessage
}

func (n *nativeEmbeddingResponse) decode(raw []byte) error {
	type vector struct {
		Values     corevector.Coordinates[float64] `json:"values"`
		Statistics map[string]json.RawMessage      `json:"statistics"`
	}
	var wire struct {
		Embeddings  []*vector `json:"embeddings"`
		Embedding   *vector   `json:"embedding"`
		Predictions []*struct {
			Embeddings *vector `json:"embeddings"`
		} `json:"predictions"`
		Metadata struct {
			BillableCharacterCount json.RawMessage `json:"billableCharacterCount"`
		} `json:"metadata"`
		UsageMetadata struct {
			PromptTokenCount json.RawMessage `json:"promptTokenCount"`
		} `json:"usageMetadata"`
		Truncated json.RawMessage `json:"truncated"`
	}
	if err := jsonv2.Unmarshal(raw, &wire); err != nil {
		return fmt.Errorf("%w: google: decode embeddings: %w", embedding.ErrInvalidResponse, err)
	}
	results := make([]*nativeEmbeddingResult, 0, len(wire.Embeddings)+len(wire.Predictions)+1)
	for _, item := range wire.Embeddings {
		if item == nil {
			return fmt.Errorf("%w: google: null embedding", embedding.ErrInvalidResponse)
		}
		results = append(results, &nativeEmbeddingResult{Values: item.Values, TokenCount: item.Statistics["tokenCount"], Truncated: item.Statistics["truncated"]})
	}
	for _, prediction := range wire.Predictions {
		if prediction == nil || prediction.Embeddings == nil {
			return fmt.Errorf("%w: google: null embedding prediction", embedding.ErrInvalidResponse)
		}
		item := prediction.Embeddings
		results = append(results, &nativeEmbeddingResult{Values: item.Values, TokenCount: item.Statistics["token_count"], Truncated: item.Statistics["truncated"]})
	}
	if wire.Embedding != nil {
		results = append(results, &nativeEmbeddingResult{Values: wire.Embedding.Values, TokenCount: wire.UsageMetadata.PromptTokenCount, Truncated: wire.Truncated})
	}
	n.Raw, n.Embeddings, n.BillableCharacterCount = raw, results, wire.Metadata.BillableCharacterCount
	return nil
}
