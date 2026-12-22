package hume

import (
	"context"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/speech"
)

const (
	formatFieldType   = "type"
	voiceProviderHume = "HUME_AI"
)

type speechBinding struct {
	api            *api
	defaultOptions speech.Options
}

func newSpeechBinding(ctx context.Context, config SpeechModelConfig) (*speechBinding, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	api, err := newAPI(ctx, config.apiConfig())
	if err != nil {
		return nil, err
	}
	return &speechBinding{api: api, defaultOptions: config.DefaultOptions.Clone()}, nil
}

func (s *speechBinding) buildAPIRequest(req *speech.Request) (*ttsRequest, error) {
	options, err := s.defaultOptions.Resolve(req.Options)
	if err != nil {
		return nil, err
	}
	// Octave 2 needs a voice, but a request may supply it, so only the
	// effective request has to carry one.
	if options.Model == ModelOctave2 && options.Voice == "" {
		return nil, errors.New("hume: speech: Octave 2 requires Options.Voice")
	}
	body, err := mapSpeechOptions(options)
	if err != nil {
		return nil, err
	}
	body.Utterances[0].Text = req.Text
	return body, nil
}

// mapSpeechOptions joins Core's options with the native ones into the single
// utterance Core can represent. A native option that refines a voice or format
// the request does not choose would have nothing to act on, so it is refused.
func mapSpeechOptions(options speech.Options) (*ttsRequest, error) {
	if options.Model != ModelOctave1 && options.Model != ModelOctave2 {
		return nil, fmt.Errorf("hume: speech: model must be %q or %q", ModelOctave1, ModelOctave2)
	}
	switch options.OutputFormat {
	case "", audioFormatMP3, audioFormatWAV, audioFormatPCM:
	default:
		return nil, errors.New("hume: speech: output_format must be mp3, wav, or pcm")
	}
	native, _, err := options.Extensions.Decode[speechOptions](SpeechRequestExtensionKey)
	if err != nil {
		return nil, err
	}
	if native.NumGenerations != nil && *native.NumGenerations != 1 {
		return nil, errors.New("hume: speech: num_generations must be 1 for Core's single-output response")
	}
	if native.Format.Len() > 0 && options.OutputFormat == "" {
		return nil, errors.New("hume: native format options require Options.OutputFormat")
	}
	if err := native.Format.SetCoreFields(metadata.CoreField{Name: formatFieldType, Value: options.OutputFormat}); err != nil {
		return nil, fmt.Errorf("hume: extension %q format: %w", SpeechRequestExtensionKey, err)
	}
	spoken := utterance{Speed: options.Speed}
	switch len(native.Utterances) {
	case 0:
	case 1:
		spoken.utteranceOptions = native.Utterances[0]
	default:
		return nil, errors.New("hume: multiple utterances cannot be represented by Core's single-text request")
	}
	voiceSettings := spoken.utteranceOptions.Voice
	switch {
	case options.Voice != "":
		spoken.Voice = &voice{ID: options.Voice, voiceOptions: voiceOptions{Provider: voiceProviderHume}}
		if voiceSettings != nil && voiceSettings.Provider != "" {
			spoken.Voice.Provider = voiceSettings.Provider
		}
	case voiceSettings != nil:
		return nil, errors.New("hume: native voice options require Options.Voice")
	}
	return &ttsRequest{Version: options.Model, Utterances: []utterance{spoken}, speechOptions: native}, nil
}
