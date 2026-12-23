package deepgram

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"net/url"
	"strconv"

	"github.com/Tangerg/scope/core/invocation"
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
		APIKey:     s.APIKey,
		BaseURL:    s.BaseURL,
		HTTPClient: s.HTTPClient,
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
	if err := s.MaxResponseBytes.Validate(); err != nil {
		return fmt.Errorf("deepgram: MaxResponseBytes: %w", err)
	}
	_, err := mapSpeechOptions(s.DefaultOptions)
	return err
}

var _ speech.Model = (*SpeechModel)(nil)
var _ speech.Streamer = (*SpeechModel)(nil)

type SpeechModel struct {
	api            *api
	defaultOptions speech.Options
	maxAudioBytes  int64
}

func NewSpeechModel(ctx context.Context, config SpeechModelConfig) (*SpeechModel, error) {
	if err := config.validateDefaults(); err != nil {
		return nil, err
	}

	api, err := newAPI(ctx, config.apiConfig())
	if err != nil {
		return nil, err
	}

	return &SpeechModel{
		api:            api,
		defaultOptions: config.DefaultOptions.Clone(),
		maxAudioBytes:  config.MaxResponseBytes.Bytes(),
	}, nil
}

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
		{name: fieldText},
	}, native.Extra)
}

type speechResponseMetadata struct {
	RequestID string `json:"request_id,omitempty"`
}

func newSpeechResponseMetadata(headers http.Header) (speech.ResponseMetadata, error) {
	responseMetadata := speech.ResponseMetadata{Model: headers.Get(headerModelName)}
	err := responseMetadata.Extra.Set(SpeechResponseExtensionKey, speechResponseMetadata{RequestID: headers.Get(headerRequestID)})
	return responseMetadata, err
}

func (s *SpeechModel) Call(ctx context.Context, req *speech.Request) (*speech.Response, error) {
	return speech.Collect(s.Stream(ctx, req), s.maxAudioBytes)
}

func (s *SpeechModel) Stream(ctx context.Context, req *speech.Request) iter.Seq2[*speech.Response, error] {
	return func(yield func(*speech.Response, error) bool) {
		resolved, err := req.Resolve(s.defaultOptions)
		if err != nil {
			yield(nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err})
			return
		}
		query, err := mapSpeechOptions(resolved.Options)
		if err != nil {
			yield(nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err})
			return
		}
		response, err := s.api.speakStream(ctx, resolved.Text, query)
		if err != nil {
			yield(nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err})
			return
		}
		responseMetadata, err := newSpeechResponseMetadata(response.Header)
		if err != nil {
			yield(nil, errors.Join(err, response.Body.Close()))
			return
		}
		speech.StreamBody(ctx, response.Body, response.Header.Get(headerContentType), responseMetadata)(yield)
	}
}
