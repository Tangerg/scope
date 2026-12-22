package deepgram

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"net/url"
	"strconv"
	"sync"

	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/speech"
)

type SpeechModelConfig struct {
	APIKey           string
	DefaultOptions   speech.Options
	BaseURL          string
	HTTPClient       *http.Client
	MaxResponseBytes speech.AudioByteLimit
}

func (s SpeechModelConfig) apiConfig() apiConfig {
	return apiConfig{
		APIKey:           s.APIKey,
		BaseURL:          s.BaseURL,
		HTTPClient:       s.HTTPClient,
		MaxResponseBytes: s.MaxResponseBytes.Bytes(),
	}
}

func (s SpeechModelConfig) Validate() error {
	if err := s.validateDefaults(); err != nil {
		return err
	}
	return s.apiConfig().validate()
}

func (s SpeechModelConfig) validateDefaults() error {
	if err := s.DefaultOptions.Validate(); err != nil {
		return err
	}
	_, err := mapSpeechOptions(s.DefaultOptions)
	return err
}

var _ speech.Model = (*SpeechModel)(nil)
var _ speech.Streamer = (*SpeechModel)(nil)

// SpeechModel wraps Deepgram's /v1/speak endpoint. Supported models
// include the Aura family ("aura-asteria-en", "aura-luna-en", ...) and
// Aura-2 ("aura-2-thalia-en"); Deepgram uses model+voice fused as one
// id, so [speech.Options].Voice is unused and [speech.Options].Model carries
// the full picker.
type SpeechModel struct {
	api            *api
	defaultOptions speech.Options
	maxAudioBytes  int64
}

func NewSpeechModel(ctx context.Context, config SpeechModelConfig) (*SpeechModel, error) {
	if err := config.validateDefaults(); err != nil {
		return nil, err
	}

	settings := config.apiConfig()
	api, err := newAPI(ctx, settings)
	if err != nil {
		return nil, err
	}

	return &SpeechModel{
		api:            api,
		defaultOptions: config.DefaultOptions.Clone(),
		maxAudioBytes:  settings.MaxResponseBytes,
	}, nil
}

// speechOptions are the speak parameters Core has no option for.
type speechOptions struct {
	SampleRate *int       `json:"sample_rate,omitzero"`
	BitRate    *int       `json:"bit_rate,omitzero"`
	Extra      url.Values `json:"extra,omitzero"`
}

func (s speechOptions) validateFor(encoding string) error {
	if s.SampleRate != nil {
		if *s.SampleRate <= 0 {
			return errors.New("deepgram: speech: sample_rate must be positive when supplied")
		}
		switch encoding {
		case formatMP3, formatOPUS, formatAAC:
			return fmt.Errorf("deepgram: speech: sample_rate is not configurable for %q", encoding)
		}
	}
	if s.BitRate != nil {
		if *s.BitRate <= 0 {
			return errors.New("deepgram: speech: bit_rate must be positive when supplied")
		}
		switch encoding {
		case formatLINEAR16, formatMULAW, formatALAW, formatFLAC:
			return fmt.Errorf("deepgram: speech: bit_rate is not configurable for %q", encoding)
		}
	}
	return nil
}

func mapSpeechOptions(options speech.Options) (url.Values, error) {
	if options.Voice != "" {
		return nil, errors.New("deepgram: speech: unsupported option: voice")
	}
	var encoding, container string
	switch options.OutputFormat {
	case "":
	case formatWAV:
		encoding, container = formatLINEAR16, formatWAV
	case formatMP3, formatFLAC, formatAAC, formatOPUS, formatMULAW, formatALAW, formatLINEAR16:
		encoding = options.OutputFormat
	default:
		return nil, fmt.Errorf("deepgram: speech: unsupported output format %q", options.OutputFormat)
	}
	// Deepgram documents the speed range as 0.7 to 1.5 for the Aura-2 voices
	// this endpoint serves, and narrows the recommendation to 0.9 to 1.5 for
	// Spanish. The wider documented bound is the one enforced; a per-language
	// recommendation is guidance for the caller, not a limit of the API.
	var speed string
	if options.Speed != 0 {
		if options.Speed < minimumSpeechSpeed || options.Speed > maximumSpeechSpeed {
			return nil, errors.New("deepgram: speech: speed must be between 0.7 and 1.5")
		}
		speed = strconv.FormatFloat(options.Speed, 'f', -1, 64)
	}
	native, _, err := options.Extensions.Decode[speechOptions](SpeechRequestExtensionKey)
	if err != nil {
		return nil, err
	}
	if err := native.validateFor(encoding); err != nil {
		return nil, err
	}
	return encodeQuery([]queryParameter{
		stringParameter(fieldModel, options.Model),
		stringParameter(fieldEncoding, encoding),
		stringParameter(fieldContainer, container),
		intParameter(fieldSampleRate, native.SampleRate),
		intParameter(fieldBitRate, native.BitRate),
		stringParameter(fieldSpeed, speed),
		// The body carries the text; a query parameter would compete with it.
		{name: fieldText},
	}, native.Extra)
}

type speechResponseMetadata struct {
	ContentType string `json:"content_type"`
	ModelName   string `json:"model_name"`
	RequestID   string `json:"request_id"`
}

func (s *SpeechModel) buildResponse(audio []byte, hdr http.Header) (*speech.Response, error) {
	if len(audio) == 0 {
		return nil, fmt.Errorf("%w: deepgram: speech response contained no audio", speech.ErrInvalidResponse)
	}
	output, err := speech.NewOutput(hdr.Get(headerContentType), audio, metadata.Map{})
	if err != nil {
		return nil, err
	}
	meta := &speech.ResponseMetadata{Model: hdr.Get(headerModelName)}
	if requestID := hdr.Get(headerRequestID); requestID != "" {
		if err := meta.Extra.Set(metadataRequestID, requestID); err != nil {
			return nil, err
		}
	}
	if err := meta.Extra.Set(SpeechResponseExtensionKey, speechResponseMetadata{
		ContentType: hdr.Get(headerContentType),
		ModelName:   hdr.Get(headerModelName),
		RequestID:   hdr.Get(headerRequestID),
	}); err != nil {
		return nil, err
	}
	return speech.NewResponse(output, meta)
}

func (s *SpeechModel) Call(ctx context.Context, req *speech.Request) (*speech.Response, error) {
	return speech.Collect(s.Stream(ctx, req), s.maxAudioBytes)
}

func (s *SpeechModel) Stream(ctx context.Context, req *speech.Request) iter.Seq2[*speech.Response, error] {
	return func(yield func(*speech.Response, error) bool) {
		if err := req.Validate(); err != nil {
			yield(nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err})
			return
		}
		options, err := s.defaultOptions.Resolve(req.Options)
		if err != nil {
			yield(nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err})
			return
		}
		query, err := mapSpeechOptions(options)
		if err != nil {
			yield(nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err})
			return
		}
		body, hdr, err := s.api.speakStream(ctx, req.Text, query)
		if err != nil {
			yield(nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err})
			return
		}
		closeBody := sync.OnceValue(body.Close)
		defer func() { _ = closeBody() }()

		received := false
		for chunk, err := range speech.ReadChunks(body) {
			if err != nil {
				yield(nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: errors.Join(err, closeBody())})
				return
			}
			out, err := s.buildResponse(chunk, hdr)
			if err != nil {
				yield(nil, err)
				return
			}
			received = true
			if !yield(out, nil) {
				return
			}
		}
		if err := errors.Join(ctx.Err(), closeBody()); err != nil {
			yield(nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err})
			return
		}
		if !received {
			yield(nil, fmt.Errorf("deepgram: %w: speech stream returned no audio", speech.ErrInvalidResponse))
		}
	}
}
