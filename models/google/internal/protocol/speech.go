package protocol

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"iter"

	"google.golang.org/genai"

	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/speech"
)

const (
	speechResponseModalitiesField = "responseModalities"
	speechConfigField             = "speechConfig"
	speechVoiceConfigField        = "voiceConfig"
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

var (
	_ speech.Model    = (*SpeechModel)(nil)
	_ speech.Streamer = (*SpeechModel)(nil)
)

type SpeechModel struct {
	client           *GenerationClient
	provider         string
	defaultOptions   speech.Options
	maxResponseBytes int64
}

func NewSpeechModel(ctx context.Context, config SpeechModelConfig) (*SpeechModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}

	client, err := NewGenerationClient(ctx, config.Client, speech.ErrInvalidResponse)
	if err != nil {
		return nil, err
	}

	return &SpeechModel{
		client:           client,
		provider:         config.Provider,
		defaultOptions:   config.DefaultOptions.Clone(),
		maxResponseBytes: config.MaxResponseBytes.Bytes(),
	}, nil
}

func (s *SpeechModel) Call(ctx context.Context, req *speech.Request) (*speech.Response, error) {
	modelName, contents, config, err := s.buildRequest(req)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}

	apiResp, err := s.client.GenerateContent(ctx, modelName, contents, config)
	if err != nil {
		return nil, err
	}
	if err = validateProtocolCompletion(apiResp); err != nil {
		return nil, fmt.Errorf("google: speech: %w", GenerationFailure(speech.ErrInvalidResponse, err))
	}
	var format speechAudioFormat
	output, err := format.output(apiResp, s.maxResponseBytes)
	if err != nil {
		return nil, err
	}
	meta, err := s.responseMetadata(apiResp, apiResp.ModelVersion)
	if err != nil {
		return nil, err
	}
	return speech.NewResponse(output, meta)
}

func (s *SpeechModel) Stream(ctx context.Context, req *speech.Request) iter.Seq2[*speech.Response, error] {
	return func(yield func(*speech.Response, error) bool) {
		modelName, contents, config, err := s.buildRequest(req)
		if err != nil {
			yield(nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err})
			return
		}
		stream := speechStream{model: s}
		for chunk, err := range s.client.GenerateContentStream(ctx, modelName, contents, config) {
			if err != nil {
				yield(nil, stream.generation.failure(err))
				return
			}
			released, err := stream.accept(chunk)
			if released != nil && !yield(released, nil) {
				return
			}
			if err != nil {
				yield(nil, err)
				return
			}
		}
		if err := ctx.Err(); err != nil {
			yield(nil, err)
			return
		}
		yield(stream.finish())
	}
}

func (s *SpeechModel) buildRequest(req *speech.Request) (string, []*genai.Content, *genai.GenerateContentConfig, error) {
	req, err := req.Resolve(s.defaultOptions)
	if err != nil {
		return "", nil, nil, err
	}
	config, err := mapSpeechOptions(s.provider, req.Options)
	if err != nil {
		return "", nil, nil, err
	}
	contents := []*genai.Content{genai.NewContentFromText(req.Text, genai.RoleUser)}
	return req.Options.Model, contents, config, nil
}

func (s *SpeechModel) responseMetadata(apiResp *genai.GenerateContentResponse, model string) (*speech.ResponseMetadata, error) {
	meta := &speech.ResponseMetadata{Model: model}
	if err := PreserveNativeResponse(&meta.Extra, protocolKey(s.provider, SpeechResponseExtensionSuffix), apiResp); err != nil {
		return nil, err
	}
	return meta, nil
}

func mapSpeechOptions(provider string, effectiveOptions speech.Options) (*genai.GenerateContentConfig, error) {
	switch {
	case effectiveOptions.OutputFormat != "":
		return nil, errors.New("google: speech: output_format is not supported")
	case effectiveOptions.Speed != 0:
		return nil, errors.New("google: speech: speed is not supported")
	}
	config, fields, err := decodeSingleCandidateConfig(effectiveOptions.Extensions, protocolKey(provider, SpeechRequestExtensionSuffix))
	if err != nil {
		return nil, err
	}
	if _, found := fields[speechResponseModalitiesField]; found {
		return nil, fmt.Errorf("google: speech: %s belongs to the audio capability: %w", speechResponseModalitiesField, metadata.ErrCoreOwnedField)
	}
	if raw, found := fields[speechConfigField]; found {
		var speechFields map[string]json.RawMessage
		if err := jsonv2.Unmarshal(raw, &speechFields); err != nil {
			return nil, err
		}
		if _, found := speechFields[speechVoiceConfigField]; found {
			return nil, fmt.Errorf("google: speech: native %s: %w", speechVoiceConfigField, metadata.ErrCoreOwnedField)
		}
	}
	config.ResponseModalities = []string{string(genai.ModalityAudio)}
	if effectiveOptions.Voice != "" {
		if config.SpeechConfig == nil {
			config.SpeechConfig = &genai.SpeechConfig{}
		}
		if config.SpeechConfig.MultiSpeakerVoiceConfig != nil {
			return nil, errors.New("google: speech: Core Voice conflicts with multi-speaker configuration")
		}
		config.SpeechConfig.VoiceConfig = &genai.VoiceConfig{Voice: effectiveOptions.Voice}
	}
	return config, nil
}
