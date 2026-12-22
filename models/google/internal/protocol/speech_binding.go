package protocol

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"mime"

	"google.golang.org/genai"

	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/speech"
)

const (
	speechResponseModalitiesField = "responseModalities"
	speechConfigField             = "speechConfig"
	speechVoiceConfigField        = "voiceConfig"
)

// speechBinding is shared by the unary and streaming models, which serve
// disjoint model families; admitModel gates the defaults and every resolved
// request, so a request override cannot reach the other family.
type speechBinding struct {
	client           *GenerationClient
	provider         string
	defaultOptions   speech.Options
	maxResponseBytes int64
	admitModel       func(model string) error
}

func newSpeechBinding(ctx context.Context, config SpeechModelConfig, admitModel func(model string) error) (*speechBinding, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	if err := admitModel(config.DefaultOptions.Model); err != nil {
		return nil, err
	}

	client, err := NewGenerationClient(ctx, config.Client, speech.ErrInvalidResponse)
	if err != nil {
		return nil, err
	}

	return &speechBinding{
		client:           client,
		provider:         config.Provider,
		defaultOptions:   config.DefaultOptions.Clone(),
		maxResponseBytes: config.MaxResponseBytes.Bytes(),
		admitModel:       admitModel,
	}, nil
}

func (s *speechBinding) buildAPITTSRequest(req *speech.Request) (string, []*genai.Content, *genai.GenerateContentConfig, error) {
	req, err := req.Resolve(s.defaultOptions)
	if err != nil {
		return "", nil, nil, err
	}
	if err = s.admitModel(req.Options.Model); err != nil {
		return "", nil, nil, err
	}
	config, err := mapSpeechOptions(s.provider, req.Options)
	if err != nil {
		return "", nil, nil, err
	}
	contents := []*genai.Content{genai.NewContentFromText(req.Text, genai.RoleUser)}
	return req.Options.Model, contents, config, nil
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
		config.SpeechConfig.VoiceConfig = &genai.VoiceConfig{PrebuiltVoiceConfig: &genai.PrebuiltVoiceConfig{VoiceName: effectiveOptions.Voice}}
	}
	return config, nil
}

// errNoAudio signals "this chunk contained no audio Parts". Returned by
// audioOutput so the streaming loop can skip such chunks without
// terminating the whole stream.
var errNoAudio = errors.New("google: tts chunk has no audio inline-data parts")

func (s *speechBinding) audioOutput(apiResp *genai.GenerateContentResponse, format *speechAudioFormat, maxAudioBytes int64) (*speech.Output, error) {
	if apiResp == nil || len(apiResp.Candidates) == 0 {
		return nil, errNoAudio
	}

	if apiResp.Candidates[0] == nil {
		return nil, errors.New("google: speech: null candidate")
	}
	if apiResp.Candidates[0].Content == nil {
		return nil, errNoAudio
	}

	response, err := speech.Collect(func(yield func(*speech.Response, error) bool) {
		received := false
		for index, part := range apiResp.Candidates[0].Content.Parts {
			if err := validateGenerationPart(part); err != nil {
				yield(nil, fmt.Errorf("google: speech: %w: content.parts[%d]: %w", speech.ErrInvalidResponse, index, err))
				return
			}
			if part.InlineData == nil || len(part.InlineData.Data) == 0 {
				continue
			}
			if err := format.accept(part.InlineData.MIMEType); err != nil {
				yield(nil, err)
				return
			}
			received = true
			if !yield(&speech.Response{Output: &speech.Output{MIME: string(*format), Audio: part.InlineData.Data}}, nil) {
				return
			}
		}
		if !received {
			yield(nil, errNoAudio)
		}
	}, maxAudioBytes)
	if err != nil {
		return nil, err
	}

	return response.Output, nil
}

func (s *speechBinding) responseMetadata(apiResp *genai.GenerateContentResponse, model string) (*speech.ResponseMetadata, error) {
	meta := &speech.ResponseMetadata{Model: model}
	if err := PreserveNativeResponse(&meta.Extra, protocolKey(s.provider, SpeechResponseExtensionSuffix), apiResp); err != nil {
		return nil, err
	}
	return meta, nil
}

// Concatenated audio must retain one encoding and sample rate across all parts
// and stream chunks; a new header cannot make earlier bytes use a new format.
type speechAudioFormat string

func (s *speechAudioFormat) accept(value string) error {
	mediaType, parameters, err := mime.ParseMediaType(value)
	if err != nil || media.Type(mediaType).TopLevel() != media.TopLevelAudio {
		return fmt.Errorf("google: %w: invalid speech MIME type %q", speech.ErrInvalidResponse, value)
	}
	canonical := speechAudioFormat(mime.FormatMediaType(mediaType, parameters))
	if *s != "" && *s != canonical {
		return fmt.Errorf("google: %w: speech format changed from %q to %q", speech.ErrInvalidResponse, *s, canonical)
	}
	*s = canonical
	return nil
}
