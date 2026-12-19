package rerank

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"math"
	"slices"

	"github.com/Tangerg/scope/core/internal/modelid"
	"github.com/Tangerg/scope/core/internal/wirejson"
	"github.com/Tangerg/scope/core/metadata"
)

// Score preserves a model's finite relevance value, with higher values ranking
// first. Its scale is model- and query-dependent, so it is not a probability and
// must not be compared across models or queries. JSON requires a number.
type Score float64

func (s Score) Float64() float64 { return float64(s) }

func (s Score) Validate() error {
	value := float64(s)
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return fmt.Errorf("%w: score must be finite, got %v", ErrInvalidResponse, value)
	}
	return nil
}

func (s *Score) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := s.Validate(); err != nil {
		return err
	}
	return wirejson.Encode(encoder, (*wireScore)(s))
}

func (s *Score) UnmarshalJSON(data []byte) error {
	var decoded *wireScore
	if err := jsonv2.Unmarshal(data, &decoded, jsonv2.RejectUnknownMembers(true)); err != nil {
		return fmt.Errorf("%w: decode score: %w", ErrInvalidResponse, err)
	}
	if decoded == nil {
		return fmt.Errorf("%w: score must not be null", ErrInvalidResponse)
	}
	candidate := Score(*decoded)
	if err := candidate.Validate(); err != nil {
		return err
	}
	*s = candidate
	return nil
}

// Result relates one input document index to its model-native relevance.
// JSON requires both fields; neither may be absent or null.
type Result struct {
	Index int   `json:"index"`
	Score Score `json:"score"`
}

func NewResult(index int, score Score) (*Result, error) {
	result := &Result{Index: index, Score: score}
	if err := result.Validate(); err != nil {
		return nil, fmt.Errorf("rerank: create result: %w", err)
	}
	return result, nil
}

func (r *Result) Validate() error {
	if r == nil {
		return fmt.Errorf("%w: result must not be nil", ErrInvalidResponse)
	}
	if r.Index < 0 {
		return fmt.Errorf("%w: result index must not be negative", ErrInvalidResponse)
	}
	if err := r.Score.Validate(); err != nil {
		return err
	}
	return nil
}

func (r *Result) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := r.Validate(); err != nil {
		return err
	}
	return wirejson.Encode(encoder, (*wireResult)(r))
}

func (r *Result) UnmarshalJSON(data []byte) error {
	var decoded struct {
		Index *int   `json:"index"`
		Score *Score `json:"score"`
	}
	if err := jsonv2.Unmarshal(data, &decoded, jsonv2.RejectUnknownMembers(true)); err != nil {
		return fmt.Errorf("%w: decode result: %w", ErrInvalidResponse, err)
	}
	if decoded.Index == nil || decoded.Score == nil {
		return fmt.Errorf("%w: result requires index and score", ErrInvalidResponse)
	}
	candidate := Result{Index: *decoded.Index, Score: *decoded.Score}
	if err := candidate.Validate(); err != nil {
		return err
	}
	*r = candidate
	return nil
}

// Usage records a reported input token count. JSON requires input_tokens even
// when zero; unreported usage belongs to a nil ResponseMetadata.Usage.
type Usage struct {
	InputTokens int64 `json:"input_tokens"`
}

func (u Usage) validate() error {
	if u.InputTokens < 0 {
		return fmt.Errorf("%w: input tokens must not be negative", ErrInvalidResponse)
	}
	return nil
}

func (u *Usage) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := u.validate(); err != nil {
		return err
	}
	return wirejson.Encode(encoder, (*wireUsage)(u))
}

func (u *Usage) UnmarshalJSON(data []byte) error {
	var decoded struct {
		InputTokens *int64 `json:"input_tokens"`
	}
	if err := jsonv2.Unmarshal(data, &decoded, jsonv2.RejectUnknownMembers(true)); err != nil {
		return fmt.Errorf("%w: decode usage: %w", ErrInvalidResponse, err)
	}
	if decoded.InputTokens == nil {
		return fmt.Errorf("%w: usage requires input_tokens", ErrInvalidResponse)
	}
	candidate := Usage{InputTokens: *decoded.InputTokens}
	if err := candidate.validate(); err != nil {
		return err
	}
	*u = candidate
	return nil
}

type ResponseMetadata struct {
	Model string       `json:"model"`
	Usage *Usage       `json:"usage,omitzero"`
	Extra metadata.Map `json:"extra,omitzero"`
}

func (r *ResponseMetadata) validate() error {
	if r == nil {
		return nil
	}
	if err := modelid.Validate(r.Model); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidResponse, err)
	}
	if r.Usage != nil {
		if err := r.Usage.validate(); err != nil {
			return err
		}
	}
	return nil
}

func (r *ResponseMetadata) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := r.validate(); err != nil {
		return err
	}
	return wirejson.Encode(encoder, (*wireResponseMetadata)(r))
}

func (r *ResponseMetadata) UnmarshalJSON(data []byte) error {
	return wirejson.Decode(data, (*wireResponseMetadata)(r), ErrInvalidResponse, "response metadata", func(candidate *wireResponseMetadata) error {
		return (*ResponseMetadata)(candidate).validate()
	})
}

// Response is a relevance-descending subset of the input document indices.
type Response struct {
	Results  []*Result         `json:"results"`
	Metadata *ResponseMetadata `json:"metadata,omitzero"`
}

func NewResponse(results []*Result, responseMetadata *ResponseMetadata) (*Response, error) {
	response := &Response{Results: slices.Clone(results), Metadata: responseMetadata}
	if err := response.Validate(); err != nil {
		return nil, fmt.Errorf("rerank: create response: %w", err)
	}
	return response, nil
}

func (r *Response) Validate() error {
	if r == nil {
		return fmt.Errorf("%w: nil response", ErrInvalidResponse)
	}
	if len(r.Results) == 0 {
		return fmt.Errorf("%w: at least one result is required", ErrInvalidResponse)
	}
	seen := make(map[int]struct{}, len(r.Results))
	for index, result := range r.Results {
		if err := result.Validate(); err != nil {
			return fmt.Errorf("%w: results[%d]: %w", ErrInvalidResponse, index, err)
		}
		if _, duplicate := seen[result.Index]; duplicate {
			return fmt.Errorf("%w: document index %d appears more than once", ErrInvalidResponse, result.Index)
		}
		seen[result.Index] = struct{}{}
		if index > 0 && r.Results[index-1].Score < result.Score {
			return fmt.Errorf("%w: results are not sorted by descending score at index %d", ErrInvalidResponse, index)
		}
	}
	if err := r.Metadata.validate(); err != nil {
		return fmt.Errorf("%w: metadata: %w", ErrInvalidResponse, err)
	}
	return nil
}

func (r *Response) ValidateFor(request *Request) error {
	if err := request.Validate(); err != nil {
		return err
	}
	if err := r.Validate(); err != nil {
		return err
	}
	want := request.Options.ResultLimit(len(request.Documents))
	if len(r.Results) != want {
		return fmt.Errorf("%w: got %d results, want %d", ErrInvalidResponse, len(r.Results), want)
	}
	for position, result := range r.Results {
		if result.Index >= len(request.Documents) {
			return fmt.Errorf("%w: results[%d] index %d is out of range for %d documents", ErrInvalidResponse, position, result.Index, len(request.Documents))
		}
	}
	return nil
}

func (r *Response) First() *Result {
	if r == nil || len(r.Results) == 0 {
		return nil
	}
	return r.Results[0]
}

func (r *Response) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := r.Validate(); err != nil {
		return err
	}
	return wirejson.Encode(encoder, (*wireResponse)(r))
}

func (r *Response) UnmarshalJSON(data []byte) error {
	return wirejson.Decode(data, (*wireResponse)(r), ErrInvalidResponse, "response", func(candidate *wireResponse) error {
		return (*Response)(candidate).Validate()
	})
}

type wireScore Score

func (Score) JSONSchemaModel() any { return wireScore(0) }

type wireResult Result

func (Result) JSONSchemaModel() any { return wireResult{} }

type wireUsage Usage

func (Usage) JSONSchemaModel() any { return wireUsage{} }

type wireResponseMetadata ResponseMetadata

func (ResponseMetadata) JSONSchemaModel() any { return wireResponseMetadata{} }

type wireResponse Response

func (Response) JSONSchemaModel() any { return wireResponse{} }
