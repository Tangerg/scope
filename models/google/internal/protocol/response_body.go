package protocol

import (
	"bytes"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/invocation"
	corevector "github.com/Tangerg/scope/core/vector"
	"github.com/Tangerg/scope/httpguard"
)

// nativeResponseTransport owns the one native document its operation receives.
// The SDK converts response JSON through scalar DTOs and loses field presence,
// so admit reads the document first and returns what the SDK is left to decode.
// Read errors occur outside the SDK's retry loop.
type nativeResponseTransport struct {
	next    http.RoundTripper
	admit   func(document []byte) ([]byte, error)
	request *embeddingRequest
	failure *httpguard.ResponseError
}

func (n *nativeResponseTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if n.request != nil {
		if err := n.request.projectionErr; err != nil {
			if request.Body != nil {
				err = errors.Join(err, request.Body.Close())
			}
			return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
		}
		n.request.dispatched = true
	}
	n.failure = nil
	response, err := httpguard.ResponseBodyLimit(httpguard.DefaultMaxJSONResponseBytes).Apply(request, n.next.RoundTrip)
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
	if response.Body == nil {
		if response.ContentLength > 0 && request.Method != http.MethodHead {
			return response, nil
		}
		response.Body = http.NoBody
	}
	response.Body = &nativeResponseBody{source: response.Body, admit: n.admit}
	return response, nil
}

func (n *nativeResponseTransport) responseError(cause error) error {
	if n.failure != nil {
		return fmt.Errorf("%w: %w", n.failure, cause)
	}
	return wrapError(cause)
}

type nativeResponseBody struct {
	source io.ReadCloser
	admit  func(document []byte) ([]byte, error)
	reader *bytes.Reader
	err    error
}

func (n *nativeResponseBody) Read(buffer []byte) (int, error) {
	if n.reader == nil {
		var document []byte
		document, n.err = io.ReadAll(n.source)
		if n.err == nil {
			document, n.err = n.admit(document)
		}
		n.reader = bytes.NewReader(document)
	}
	if n.err != nil {
		return 0, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: n.err}
	}
	return n.reader.Read(buffer)
}

func (n *nativeResponseBody) Close() error { return n.source.Close() }

func admitTokenCount(document []byte) ([]byte, error) {
	var response struct {
		TotalTokens *int32 `json:"totalTokens"`
	}
	if err := jsonv2.Unmarshal(document, &response); err != nil {
		return nil, fmt.Errorf("google: decode countTokens response: %w", err)
	}
	if response.TotalTokens == nil || *response.TotalTokens < 0 {
		return nil, errors.New("google: countTokens response requires nonnegative totalTokens")
	}
	return document, nil
}

type nativeEmbeddingResponse struct {
	Embeddings             []*nativeEmbeddingResult
	BillableCharacterCount json.RawMessage
}

type nativeEmbeddingResult struct {
	Values     corevector.Coordinates[float64]
	TokenCount json.RawMessage
	Truncated  json.RawMessage
}

// admit decodes the embeddings itself, so the SDK, whose projection is
// discarded, receives an empty document instead of decoding every vector again.
func (n *nativeEmbeddingResponse) admit(document []byte) ([]byte, error) {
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
	if err := jsonv2.Unmarshal(document, &wire); err != nil {
		return nil, fmt.Errorf("%w: google: decode embeddings: %w", embedding.ErrInvalidResponse, err)
	}
	results := make([]*nativeEmbeddingResult, 0, len(wire.Embeddings)+len(wire.Predictions)+1)
	for _, item := range wire.Embeddings {
		if item == nil {
			return nil, fmt.Errorf("%w: google: null embedding", embedding.ErrInvalidResponse)
		}
		results = append(results, &nativeEmbeddingResult{Values: item.Values, TokenCount: item.Statistics["tokenCount"], Truncated: item.Statistics["truncated"]})
	}
	for _, prediction := range wire.Predictions {
		if prediction == nil || prediction.Embeddings == nil {
			return nil, fmt.Errorf("%w: google: null embedding prediction", embedding.ErrInvalidResponse)
		}
		item := prediction.Embeddings
		results = append(results, &nativeEmbeddingResult{Values: item.Values, TokenCount: item.Statistics["token_count"], Truncated: item.Statistics["truncated"]})
	}
	if wire.Embedding != nil {
		results = append(results, &nativeEmbeddingResult{Values: wire.Embedding.Values, TokenCount: wire.UsageMetadata.PromptTokenCount, Truncated: wire.Truncated})
	}
	n.Embeddings, n.BillableCharacterCount = results, wire.Metadata.BillableCharacterCount
	return []byte("{}"), nil
}
