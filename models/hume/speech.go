package hume

import (
	"context"
	"errors"
	"net/http"

	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/speech"
)

type SpeechModelConfig struct {
	APIKey         string
	DefaultOptions speech.Options
	BaseURL        string
	HTTPClient     *http.Client
}

func (s SpeechModelConfig) apiConfig() apiConfig {
	return apiConfig{APIKey: s.APIKey, BaseURL: s.BaseURL, HTTPClient: s.HTTPClient}
}

func (s SpeechModelConfig) Validate() error {
	if err := s.apiConfig().validate(); err != nil {
		return err
	}
	if s.DefaultOptions.Model == "" {
		return errors.New("hume: DefaultOptions.Model is required")
	}
	if err := s.DefaultOptions.Validate(); err != nil {
		return err
	}
	_, err := mapSpeechOptions(s.DefaultOptions)
	return err
}

var _ speech.Model = (*SpeechModel)(nil)

// SpeechModel wraps Hume's Octave TTS (/v0/tts). Hume's headline
// feature is emotion-aware synthesis driven by per-utterance
// "description" cues — those live on the extension-threaded provider request.
//
// [speech.Options].Voice maps onto a voice ID; voice.provider defaults to
// HUME_AI and may be set through SpeechRequestExtensionKey.
// [speech.Options].Model selects the official Octave version ("1" or "2").
type SpeechModel struct{ binding *speechBinding }

func NewSpeechModel(ctx context.Context, config SpeechModelConfig) (*SpeechModel, error) {
	binding, err := newSpeechBinding(ctx, config)
	if err != nil {
		return nil, err
	}
	return &SpeechModel{binding: binding}, nil
}

func (s *SpeechModel) Call(ctx context.Context, req *speech.Request) (*speech.Response, error) {
	body, err := s.binding.buildAPIRequest(req)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	if body.InstantMode != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: errors.New("hume: speech: instant_mode is only supported by streaming endpoints")}
	}
	apiResp, err := s.binding.api.tts(ctx, *body)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err}
	}
	return s.buildResponse(apiResp, body.Version)
}

func (s *SpeechModel) buildResponse(apiResp *ttsResponse, model string) (*speech.Response, error) {
	audio, err := apiResp.takeAudio()
	if err != nil {
		return nil, err
	}
	mimeType, err := audioFormatMIME(apiResp.Generations[0].Encoding.Format)
	if err != nil {
		return nil, err
	}
	output, err := speech.NewOutput(mimeType, audio, metadata.Map{})
	if err != nil {
		return nil, err
	}
	meta := &speech.ResponseMetadata{Model: model}
	if err := meta.Extra.Set(SpeechResponseExtensionKey, apiResp); err != nil {
		return nil, err
	}
	return speech.NewResponse(output, meta)
}
