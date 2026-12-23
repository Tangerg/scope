package openai

import (
	"context"
	"fmt"
	"net/http"

	"github.com/openai/openai-go/v4"

	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/transcription"
)

// AudioTranslationModelConfig configures an [AudioTranslationModel]. OpenAI
// accepts only the model whisper-1.
type AudioTranslationModelConfig struct {
	Provider       string
	APIKey         string
	DefaultOptions transcription.Options
	BaseURL        string
	HTTPClient     *http.Client
}

func (a AudioTranslationModelConfig) Validate() error {
	if err := validateBinding(a.Provider, apiConfig{APIKey: a.APIKey, BaseURL: a.BaseURL}); err != nil {
		return err
	}
	if err := a.DefaultOptions.Validate(); err != nil {
		return err
	}
	_, err := mapTranslationOptions(a.Provider, a.DefaultOptions)
	return err
}

var _ transcription.Model = (*AudioTranslationModel)(nil)

// AudioTranslationModel transcribes speech in any supported language into
// English. [TranscriptionModel] keeps the original language.
type AudioTranslationModel struct {
	api            *api
	provider       string
	defaultOptions transcription.Options
}

// NewAudioTranslationModel requires a provider with the endpoint
// /audio/translations.
func NewAudioTranslationModel(ctx context.Context, config AudioTranslationModelConfig) (*AudioTranslationModel, error) {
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

	return &AudioTranslationModel{
		api:            api,
		provider:       config.Provider,
		defaultOptions: config.DefaultOptions.Clone(),
	}, nil
}

func (a *AudioTranslationModel) buildAPITranslationRequest(req *transcription.Request) (*openai.AudioTranslationNewParams, error) {
	req, err := req.Resolve(a.defaultOptions)
	if err != nil {
		return nil, err
	}
	params, err := mapTranslationOptions(a.provider, req.Options)
	if err != nil {
		return nil, err
	}
	params.File, err = audioFile(req.Audio)
	if err != nil {
		return nil, err
	}
	return params, nil
}

func mapTranslationOptions(provider string, effectiveOptions transcription.Options) (*openai.AudioTranslationNewParams, error) {
	if rejectUnsupportedOptionsErr := rejectUnsupportedOptions("openai: translation", map[string]bool{
		audioFieldLanguage: effectiveOptions.Language != "",
	}); rejectUnsupportedOptionsErr != nil {
		return nil, rejectUnsupportedOptionsErr
	}

	extensionKey := provider + TranslationRequestExtensionSuffix
	params, err := decodeAudioRequest[openai.AudioTranslationNewParams](effectiveOptions.Extensions, extensionKey, audioFieldModel, audioFieldFile)
	if err != nil {
		return nil, err
	}
	if openai.AudioResponseFormat(params.ResponseFormat) == openai.AudioResponseFormatDiarizedJSON {
		return nil, fmt.Errorf("openai: extension %q response_format %q is not supported by audio translation", extensionKey, params.ResponseFormat)
	}

	params.Model = effectiveOptions.Model
	return params, nil
}

func (a *AudioTranslationModel) Call(ctx context.Context, req *transcription.Request) (*transcription.Response, error) {
	apiReq, err := a.buildAPITranslationRequest(req)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}

	apiResp, err := a.api.translation(ctx, *apiReq)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err}
	}

	return apiResp.response()
}
