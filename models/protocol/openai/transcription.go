package openai

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/openai/openai-go/v4"

	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/transcription"
)

// TranscriptionModelConfig configures a [TranscriptionModel]. A model whose
// name starts with gpt-transcribe gets Options.Language as the only element of
// the field languages, every other model as the field language.
type TranscriptionModelConfig struct {
	Provider       string
	APIKey         string
	DefaultOptions transcription.Options
	BaseURL        string
	HTTPClient     *http.Client
}

func (t TranscriptionModelConfig) Validate() error {
	if err := validateBinding(t.Provider, apiConfig{APIKey: t.APIKey, BaseURL: t.BaseURL}); err != nil {
		return err
	}
	if err := t.DefaultOptions.Validate(); err != nil {
		return err
	}
	_, err := mapTranscriptionOptions(t.Provider, t.DefaultOptions)
	return err
}

var _ transcription.Model = (*TranscriptionModel)(nil)

type TranscriptionModel struct {
	api            *api
	provider       string
	defaultOptions transcription.Options
}

func NewTranscriptionModel(ctx context.Context, config TranscriptionModelConfig) (*TranscriptionModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}

	api, err := newAPI(ctx, apiConfig{
		APIKey:     config.APIKey,
		BaseURL:    config.BaseURL,
		HTTPClient: config.HTTPClient,
	})
	if err != nil {
		return nil, err
	}

	return &TranscriptionModel{
		api:            api,
		provider:       config.Provider,
		defaultOptions: config.DefaultOptions.Clone(),
	}, nil
}

func (t *TranscriptionModel) buildAPITranscriptionRequest(req *transcription.Request) (*audioForm, error) {
	req, err := req.Resolve(t.defaultOptions)
	if err != nil {
		return nil, err
	}
	form, err := mapTranscriptionOptions(t.provider, req.Options)
	if err != nil {
		return nil, err
	}
	if err := form.attach(req.Audio); err != nil {
		return nil, err
	}
	return form, nil
}

func mapTranscriptionOptions(provider string, options transcription.Options) (*audioForm, error) {
	key := provider + TranscriptionRequestExtensionSuffix
	if options.Language != "" && strings.HasPrefix(options.Model, openai.AudioModelGPTTranscribe) {
		return newAudioForm(options, key,
			metadata.CoreField{Name: audioFieldLanguage},
			metadata.CoreField{Name: audioFieldLanguages, Value: []string{options.Language}},
		)
	}
	return newAudioForm(options, key, metadata.CoreField{Name: audioFieldLanguage, Value: options.Language})
}

type transcriptionResponse struct {
	Text *string `json:"text"`
}

func (t *transcriptionResponse) response() (*transcription.Response, error) {
	if t.Text == nil {
		return nil, fmt.Errorf("%w: openai: response requires text", transcription.ErrInvalidResponse)
	}
	output, err := transcription.NewOutput(*t.Text, metadata.Map{})
	if err != nil {
		return nil, err
	}
	return transcription.NewResponse(output, &transcription.ResponseMetadata{})
}

func (t *TranscriptionModel) Call(ctx context.Context, req *transcription.Request) (*transcription.Response, error) {
	form, err := t.buildAPITranscriptionRequest(req)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}

	apiResp, err := t.api.transcription(ctx, form)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err}
	}

	return apiResp.response()
}
