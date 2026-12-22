package elevenlabs

import (
	"context"
	"fmt"
	"net/http"

	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/transcription"
)

const (
	metadataLanguageCode        = "elevenlabs/language_code"
	metadataLanguageProbability = "elevenlabs/language_probability"
	metadataWords               = "elevenlabs/words"
	metadataEntities            = "elevenlabs/entities"
)

type TranscriptionModelConfig struct {
	APIKey         string
	DefaultOptions transcription.Options
	BaseURL        string
	HTTPClient     *http.Client
}

func (t TranscriptionModelConfig) apiConfig() apiConfig {
	return apiConfig{
		APIKey:     t.APIKey,
		BaseURL:    t.BaseURL,
		HTTPClient: t.HTTPClient,
	}
}

func (t TranscriptionModelConfig) Validate() error {
	if err := t.apiConfig().validate(); err != nil {
		return err
	}
	if err := t.DefaultOptions.Validate(); err != nil {
		return err
	}
	_, err := mapTranscriptionOptions(t.DefaultOptions)
	return err
}

var _ transcription.Model = (*TranscriptionModel)(nil)

// TranscriptionModel wraps ElevenLabs' /v1/speech-to-text endpoint
// (Scribe model family). Language uses transcription.Options.Language.
// Diarization and per-word timestamps use Options.Extensions under
// TranscriptionRequestExtensionKey.
type TranscriptionModel struct {
	api            *api
	defaultOptions transcription.Options
}

func NewTranscriptionModel(ctx context.Context, config TranscriptionModelConfig) (*TranscriptionModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}

	api, err := newAPI(ctx, config.apiConfig())
	if err != nil {
		return nil, err
	}

	return &TranscriptionModel{
		api:            api,
		defaultOptions: config.DefaultOptions.Clone(),
	}, nil
}

func mapTranscriptionOptions(options transcription.Options) (*transcriptionRequest, error) {
	native, _, err := options.Extensions.Decode[transcriptionOptions](TranscriptionRequestExtensionKey)
	if err != nil {
		return nil, err
	}
	apiReq := &transcriptionRequest{ModelID: options.Model, LanguageCode: options.Language, transcriptionOptions: native}
	if err := apiReq.validate(); err != nil {
		return nil, err
	}
	return apiReq, nil
}

func (t *TranscriptionModel) Call(ctx context.Context, req *transcription.Request) (*transcription.Response, error) {
	if err := req.Validate(); err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	effectiveOptions, err := t.defaultOptions.Resolve(req.Options)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	apiReq, err := mapTranscriptionOptions(effectiveOptions)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}

	audio, err := req.Audio.Bytes()
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}

	apiResp, err := t.api.transcription(ctx, audio, req.Audio.MIME, apiReq)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err}
	}

	outputMetadata, err := apiResp.outputMetadata()
	if err != nil {
		return nil, err
	}

	if apiResp.Text == nil {
		return nil, fmt.Errorf("%w: elevenlabs: transcription requires text", transcription.ErrInvalidResponse)
	}
	output, err := transcription.NewOutput(*apiResp.Text, outputMetadata)
	if err != nil {
		return nil, err
	}

	responseMetadata := &transcription.ResponseMetadata{Model: apiReq.ModelID}
	if err := responseMetadata.Extra.Set(TranscriptionResponseExtensionKey, apiResp.Raw); err != nil {
		return nil, err
	}
	return transcription.NewResponse(output, responseMetadata)
}
