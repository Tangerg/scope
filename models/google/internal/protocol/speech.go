package protocol

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/speech"
)

type SpeechModelConfig struct {
	Provider         string
	Client           ClientConfig
	DefaultOptions   speech.Options
	MaxResponseBytes speech.AudioByteLimit
}

func (s SpeechModelConfig) Validate() error {
	if err := validateBinding(s.Provider, s.Client); err != nil {
		return err
	}
	if err := s.DefaultOptions.Validate(); err != nil {
		return err
	}
	if err := s.MaxResponseBytes.Validate(); err != nil {
		return fmt.Errorf("google: MaxResponseBytes: %w", err)
	}
	_, err := mapSpeechOptions(s.Provider, s.DefaultOptions)
	return err
}

var _ speech.Model = (*SpeechModel)(nil)

// SpeechModel owns Gemini 2.5's unary-only synthesis protocol.
// Gemini 3.1 uses StreamingSpeechModel for both aggregate and streaming output.
//
// Speed and OutputFormat are not honored: Gemini's TTS has no
// playback-rate knob. GenerateContent returns 24 kHz signed 16-bit
// little-endian PCM; callers choose their own container at the application
// boundary.
type SpeechModel struct{ binding *speechBinding }

func NewSpeechModel(ctx context.Context, config SpeechModelConfig) (*SpeechModel, error) {
	binding, err := newSpeechBinding(ctx, config, validateUnarySpeechModel)
	if err != nil {
		return nil, err
	}
	return &SpeechModel{binding: binding}, nil
}

func (s *SpeechModel) Call(ctx context.Context, req *speech.Request) (*speech.Response, error) {
	modelName, contents, config, err := s.binding.buildAPITTSRequest(req)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	if modelErr := validateUnarySpeechModel(modelName); modelErr != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: modelErr}
	}

	apiResp, err := s.binding.client.GenerateContent(ctx, modelName, contents, config)
	if err != nil {
		return nil, err
	}
	if err = validateProtocolCompletion(apiResp); err != nil {
		return nil, fmt.Errorf("google: speech: %w: %w", speech.ErrInvalidResponse, err)
	}
	var format speechAudioFormat
	output, err := s.binding.audioOutput(apiResp, &format, s.binding.maxResponseBytes)
	if err != nil {
		return nil, err
	}
	meta, err := s.binding.responseMetadata(apiResp, apiResp.ModelVersion)
	if err != nil {
		return nil, err
	}
	return speech.NewResponse(output, meta)
}

func validateUnarySpeechModel(model string) error {
	if model != ModelGemini25FlashPreviewTTS && model != ModelGemini25ProPreviewTTS {
		return fmt.Errorf("google: unary speech requires %q or %q; Gemini 3.1 uses StreamingSpeechModel", ModelGemini25FlashPreviewTTS, ModelGemini25ProPreviewTTS)
	}
	return nil
}
