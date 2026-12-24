package bedrock

import (
	"context"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"

	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metadata"
	corevector "github.com/Tangerg/scope/core/vector"
)

const (
	EmbeddingRequestExtensionKey = Provider + "/embedding_request"

	titanEmbeddingIdentifier  = "amazon.titan-embed"
	cohereEmbeddingIdentifier = "cohere.embed"
	mediaTypeJSON             = "application/json"
)

// EmbeddingRequestOptions holds the request fields of an embedding that Core
// does not have. It goes under [EmbeddingRequestExtensionKey]. A field that the
// model does not have is an error.
type EmbeddingRequestOptions struct {
	// InputType tells a Cohere model what the texts are for, and is required
	// for it.
	InputType string `json:"input_type,omitempty"`
	// Truncate selects the end of a text that a Cohere model cuts when it is
	// too long.
	Truncate string `json:"truncate,omitempty"`
	// Normalize is a field of Titan Text Embeddings V2.
	Normalize *bool `json:"normalize,omitzero"`
}

type EmbeddingModelConfig struct {
	DefaultOptions embedding.Options
	Region         string
	BaseURL        string
	HTTPClient     *http.Client
	Credentials    *Credentials
}

func (e EmbeddingModelConfig) Validate() error {
	if e.DefaultOptions.Model == "" {
		return errors.New("bedrock: DefaultOptions.Model is required")
	}
	if err := e.DefaultOptions.Validate(); err != nil {
		return err
	}
	_, _, err := admitEmbeddingOptions(e.DefaultOptions)
	return err
}

func admitEmbeddingOptions(options embedding.Options) (embeddingFamily, *EmbeddingRequestOptions, error) {
	native, _, err := options.Extensions.Decode[EmbeddingRequestOptions](EmbeddingRequestExtensionKey)
	if err != nil {
		return 0, nil, err
	}
	family, err := classifyEmbeddingModel(options.Model)
	if err != nil {
		return 0, nil, err
	}
	if err := family.validateOptions(&native); err != nil {
		return 0, nil, err
	}
	return family, &native, nil
}

var _ embedding.Model = (*EmbeddingModel)(nil)

// EmbeddingModel sends one request per text to a Titan model, and one for all
// texts to a Cohere model.
type EmbeddingModel struct {
	api            *api
	defaultOptions embedding.Options
}

func NewEmbeddingModel(ctx context.Context, config EmbeddingModelConfig) (*EmbeddingModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	api, err := newAPI(ctx, apiConfig{
		Region:      config.Region,
		BaseURL:     config.BaseURL,
		HTTPClient:  config.HTTPClient,
		Credentials: config.Credentials,
	})
	if err != nil {
		return nil, err
	}
	return &EmbeddingModel{api: api, defaultOptions: config.DefaultOptions.Clone()}, nil
}

func (e *EmbeddingModel) Call(ctx context.Context, req *embedding.Request) (*embedding.Response, error) {
	req, err := req.Resolve(e.defaultOptions)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}

	family, native, err := admitEmbeddingOptions(req.Options)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}

	var batch *embeddingBatch
	switch family {
	case embeddingFamilyTitan:
		bodies, preparationErr := encodeTitanRequests(req.Texts, req.Options.Dimensions, native)
		if preparationErr != nil {
			return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: preparationErr}
		}
		batch, err = e.embedTitan(ctx, req.Options.Model, bodies)
	case embeddingFamilyCohere:
		body, preparationErr := encodeCohereRequest(req.Texts, req.Options.Dimensions, native)
		if preparationErr != nil {
			return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: preparationErr}
		}
		batch, err = e.embedCohere(ctx, req.Options.Model, len(req.Texts), body)
	default:
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: fmt.Errorf("bedrock: unsupported internal embedding family %d", family)}
	}
	if err != nil {
		return nil, err
	}

	outputs := make([]*embedding.Output, len(batch.vectors))
	for index, vector := range batch.vectors {
		output, resultErr := embedding.NewOutput(vector, metadata.Map{})
		if resultErr != nil {
			return nil, fmt.Errorf("bedrock: embedding response output %d: %w", index, resultErr)
		}
		outputs[index] = output
	}

	responseMeta := &embedding.ResponseMetadata{Model: req.Options.Model}
	if batch.hasUsage {
		responseMeta.Usage = &embedding.Usage{InputTokens: batch.inputTokens}
	}
	out := &embedding.Response{Outputs: outputs, Metadata: responseMeta}
	if err := out.ValidateFor(req); err != nil {
		return nil, err
	}
	return out, nil
}

type embeddingFamily uint8

const (
	embeddingFamilyTitan embeddingFamily = iota + 1
	embeddingFamilyCohere
)

func classifyEmbeddingModel(modelID string) (embeddingFamily, error) {
	switch {
	case strings.Contains(modelID, titanEmbeddingIdentifier):
		return embeddingFamilyTitan, nil
	case strings.Contains(modelID, cohereEmbeddingIdentifier):
		return embeddingFamilyCohere, nil
	default:
		return 0, fmt.Errorf("bedrock: embedding model %q is neither from Titan nor from Cohere", modelID)
	}
}

func (e embeddingFamily) validateOptions(native *EmbeddingRequestOptions) error {
	switch {
	case e == embeddingFamilyTitan && native.InputType != "":
		return fmt.Errorf("bedrock: embedding extension %q input_type is unsupported by Amazon Titan", EmbeddingRequestExtensionKey)
	case e == embeddingFamilyTitan && native.Truncate != "":
		return fmt.Errorf("bedrock: embedding extension %q truncate is unsupported by Amazon Titan", EmbeddingRequestExtensionKey)
	case e == embeddingFamilyCohere && native.Normalize != nil:
		return fmt.Errorf("bedrock: embedding extension %q normalize is unsupported by Cohere Embed", EmbeddingRequestExtensionKey)
	default:
		return nil
	}
}

type embeddingBatch struct {
	vectors     []corevector.Coordinates[float64]
	inputTokens int64
	hasUsage    bool
}

func (e *embeddingBatch) addInputTokens(count *int64) error {
	if count == nil {
		e.hasUsage = false
		return nil
	}
	if *count < 0 || *count > math.MaxInt64-e.inputTokens {
		return fmt.Errorf("%w: input token count is negative or overflows the batch", embedding.ErrInvalidResponse)
	}
	e.inputTokens += *count
	return nil
}

type titanEmbeddingRequest struct {
	InputText  string `json:"inputText"`
	Dimensions *int64 `json:"dimensions,omitzero"`
	Normalize  *bool  `json:"normalize,omitzero"`
}

type titanEmbeddingResponse struct {
	Embedding           corevector.Coordinates[float64] `json:"embedding"`
	InputTextTokenCount *int64                          `json:"inputTextTokenCount"`
}

func encodeTitanRequests(texts []string, dimensions *int64, native *EmbeddingRequestOptions) ([][]byte, error) {
	bodies := make([][]byte, len(texts))
	for index, text := range texts {
		request := titanEmbeddingRequest{InputText: text, Dimensions: dimensions, Normalize: native.Normalize}
		body, err := jsonv2.Marshal(request)
		if err != nil {
			return nil, fmt.Errorf("bedrock: encode Titan embedding request %d: %w", index, err)
		}
		bodies[index] = body
	}
	return bodies, nil
}

func (e *EmbeddingModel) embedTitan(ctx context.Context, modelID string, bodies [][]byte) (*embeddingBatch, error) {
	batch := &embeddingBatch{
		vectors:  make([]corevector.Coordinates[float64], 0, len(bodies)),
		hasUsage: true,
	}
	work := invocation.NoEvidence
	for index, body := range bodies {
		var response titanEmbeddingResponse
		if err := e.api.invokeEmbedding(ctx, modelID, body, &response); err != nil {
			return nil, work.Reconcile(invocation.FailureOf(fmt.Errorf("bedrock: invoke Titan embedding request %d: %w", index, err)))
		}
		work = invocation.PrerequisiteCompleted
		if len(response.Embedding) == 0 {
			return nil, fmt.Errorf("%w: bedrock: Titan embedding response %d has no float embedding", embedding.ErrInvalidResponse, index)
		}
		if err := batch.addInputTokens(response.InputTextTokenCount); err != nil {
			return nil, fmt.Errorf("bedrock: Titan embedding response %d: %w", index, err)
		}
		batch.vectors = append(batch.vectors, response.Embedding)
	}
	return batch, nil
}

type cohereEmbeddingRequest struct {
	Texts           []string `json:"texts"`
	InputType       string   `json:"input_type,omitempty"`
	Truncate        string   `json:"truncate,omitempty"`
	OutputDimension *int64   `json:"output_dimension,omitzero"`
}

type cohereEmbeddingResponse struct {
	Embeddings cohereFloatEmbeddings `json:"embeddings"`
}

type cohereFloatEmbeddings []corevector.Coordinates[float64]

func (c *cohereFloatEmbeddings) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	var vectors []corevector.Coordinates[float64]
	if decoder.PeekKind() == jsontext.KindBeginArray {
		if err := jsonv2.UnmarshalDecode(decoder, &vectors); err != nil {
			return err
		}
	} else {
		var byType struct {
			Float []corevector.Coordinates[float64] `json:"float"`
		}
		if err := jsonv2.UnmarshalDecode(decoder, &byType); err != nil {
			return err
		}
		vectors = byType.Float
	}
	if len(vectors) == 0 {
		return errors.New("bedrock: Cohere embedding response has no float embeddings")
	}
	*c = vectors
	return nil
}

func encodeCohereRequest(texts []string, dimensions *int64, native *EmbeddingRequestOptions) ([]byte, error) {
	body, err := jsonv2.Marshal(cohereEmbeddingRequest{
		Texts:           texts,
		InputType:       native.InputType,
		Truncate:        native.Truncate,
		OutputDimension: dimensions,
	})
	if err != nil {
		return nil, fmt.Errorf("bedrock: encode Cohere embedding request: %w", err)
	}
	return body, nil
}

func (e *EmbeddingModel) embedCohere(ctx context.Context, modelID string, inputCount int, body []byte) (*embeddingBatch, error) {
	var response cohereEmbeddingResponse
	if err := e.api.invokeEmbedding(ctx, modelID, body, &response); err != nil {
		return nil, invocation.FailureOf(fmt.Errorf("bedrock: invoke Cohere embedding request: %w", err))
	}

	if len(response.Embeddings) != inputCount {
		return nil, fmt.Errorf("%w: bedrock: Cohere embedding response returned %d outputs for %d inputs", embedding.ErrInvalidResponse, len(response.Embeddings), inputCount)
	}
	return &embeddingBatch{vectors: response.Embeddings}, nil
}
