package openai

import (
	"context"
	"net/http"

	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/transcription"
)

// AudioTranslationModelConfig configures an [AudioTranslationModel]. OpenAI
// accepts only the model whisper-1 and shuts the endpoint down on February 26,
// 2027.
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

func (a *AudioTranslationModel) buildAPITranslationRequest(req *transcription.Request) (*audioForm, error) {
	req, err := req.Resolve(a.defaultOptions)
	if err != nil {
		return nil, err
	}
	form, err := mapTranslationOptions(a.provider, req.Options)
	if err != nil {
		return nil, err
	}
	if err := form.attach(req.Audio); err != nil {
		return nil, err
	}
	return form, nil
}

func mapTranslationOptions(provider string, effectiveOptions transcription.Options) (*audioForm, error) {
	if rejectUnsupportedOptionsErr := rejectUnsupportedOptions("openai: translation", map[string]bool{
		audioFieldLanguage: effectiveOptions.Language != "",
	}); rejectUnsupportedOptionsErr != nil {
		return nil, rejectUnsupportedOptionsErr
	}
	return newAudioForm(effectiveOptions, provider+TranslationRequestExtensionSuffix)
}

func (a *AudioTranslationModel) Call(ctx context.Context, req *transcription.Request) (*transcription.Response, error) {
	form, err := a.buildAPITranslationRequest(req)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}

	apiResp, err := a.api.translation(ctx, form)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err}
	}

	return apiResp.response()
}
