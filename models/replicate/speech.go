package replicate

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/speech"
)

type SpeechModelConfig struct {
	APIKey         string
	DefaultOptions speech.Options
	InputSchema    SpeechInputSchema
	BaseURL        string
	HTTPClient     *http.Client

	// Polling bounds the wait for Replicate's async generation; zero
	// fields select DefaultPollInterval and DefaultSpeechPollTimeout.
	// Community TTS jobs can include cold-start latency, so the speech
	// timeout defaults higher than image.
	Polling invocation.Polling
}

func (s SpeechModelConfig) apiConfig() apiConfig {
	return apiConfig{
		APIKey:     s.APIKey,
		BaseURL:    s.BaseURL,
		HTTPClient: s.HTTPClient,
	}
}

func (s SpeechModelConfig) Validate() error {
	if err := s.apiConfig().validate(); err != nil {
		return err
	}
	if s.DefaultOptions.Model == "" {
		return errors.New("replicate: DefaultOptions.Model is required")
	}
	if err := modelReference(s.DefaultOptions.Model).validate(); err != nil {
		return err
	}
	if err := s.DefaultOptions.Validate(); err != nil {
		return err
	}
	if err := s.InputSchema.Validate(); err != nil {
		return err
	}
	if err := s.Polling.Validate(); err != nil {
		return fmt.Errorf("replicate: Polling: %w", err)
	}
	_, err := s.InputSchema.newRequest(s.DefaultOptions, "")
	return err
}

// SpeechInputSchema explicitly binds Core speech fields to one Replicate
// model version's OpenAPI schema.
type SpeechInputSchema struct {
	TextKey       string
	VoiceKey      string
	SpeedKey      string
	VoiceRequired bool
	OutputKind    FileOutputKind
}

func (s SpeechInputSchema) Validate() error {
	if s.TextKey == "" {
		return errors.New("replicate: SpeechInputSchema.TextKey is required")
	}
	if s.VoiceRequired && s.VoiceKey == "" {
		return errors.New("replicate: SpeechInputSchema.VoiceRequired requires VoiceKey")
	}
	if err := s.OutputKind.validate(); err != nil {
		return fmt.Errorf("replicate: SpeechInputSchema.%w", err)
	}
	if err := validateInputKeys(s.TextKey, s.VoiceKey, s.SpeedKey); err != nil {
		return fmt.Errorf("replicate: SpeechInputSchema %w", err)
	}
	return nil
}

func (s SpeechInputSchema) newRequest(options speech.Options, text string) (*predictionRequest, error) {
	if err := s.validateOptions(options); err != nil {
		return nil, err
	}
	return newPredictionRequest(options.Extensions, SpeechRequestExtensionKey, options.Model,
		metadata.CoreField{Name: s.TextKey, Value: text},
		metadata.CoreField{Name: s.VoiceKey, Value: options.Voice},
		metadata.CoreField{Name: s.SpeedKey, Value: options.Speed},
	)
}

func (s SpeechInputSchema) validateOptions(options speech.Options) error {
	var unsupported []string
	if options.OutputFormat != "" {
		unsupported = append(unsupported, fieldOutputFormat)
	}
	if options.Speed != 0 && s.SpeedKey == "" {
		unsupported = append(unsupported, fieldSpeed)
	}
	if options.Voice != "" && s.VoiceKey == "" {
		unsupported = append(unsupported, fieldVoice)
	}
	if len(unsupported) == 0 {
		return nil
	}
	return fmt.Errorf("replicate: speech: unsupported options: %s", strings.Join(unsupported, ", "))
}

// XTTSV2SpeechInputSchema returns the official schema binding for the pinned
// [ModelXTTSV2] version.
func XTTSV2SpeechInputSchema() SpeechInputSchema {
	return SpeechInputSchema{
		TextKey:       fieldText,
		VoiceKey:      fieldSpeaker,
		VoiceRequired: true,
		OutputKind:    FileOutputURI,
	}
}

var _ speech.Model = (*SpeechModel)(nil)

// SpeechModel wraps one explicitly bound Replicate TTS model version. It
// never infers fields from a model name: community models have independent,
// versioned schemas and must be constructed with the matching binding.
type SpeechModel struct {
	predictions    predictionRunner
	inputSchema    SpeechInputSchema
	defaultOptions speech.Options
}

func NewSpeechModel(ctx context.Context, config SpeechModelConfig) (*SpeechModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	api, err := newAPI(ctx, config.apiConfig())
	if err != nil {
		return nil, err
	}
	return &SpeechModel{
		predictions: predictionRunner{
			api:             api,
			polling:         config.Polling.Or(invocation.Polling{Interval: DefaultPollInterval, Timeout: DefaultSpeechPollTimeout}),
			output:          config.InputSchema.OutputKind,
			invalidResponse: speech.ErrInvalidResponse,
		},
		inputSchema:    config.InputSchema,
		defaultOptions: config.DefaultOptions.Clone(),
	}, nil
}

func (s *SpeechModel) Call(ctx context.Context, req *speech.Request) (*speech.Response, error) {
	effectiveOptions, apiRequest, err := s.prepareRequest(req)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	final, err := s.predictions.run(ctx, apiRequest)
	if err != nil {
		return nil, err
	}
	response, err := s.response(ctx, effectiveOptions, final)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err}
	}
	return response, nil
}

func (s *SpeechModel) prepareRequest(req *speech.Request) (speech.Options, *predictionRequest, error) {
	req, err := req.Resolve(s.defaultOptions)
	if err != nil {
		return speech.Options{}, nil, err
	}
	if req.Options.Model != s.defaultOptions.Model {
		return speech.Options{}, nil, fmt.Errorf("replicate: speech: model override %q does not match bound schema for %q", req.Options.Model, s.defaultOptions.Model)
	}
	if s.inputSchema.VoiceRequired && req.Options.Voice == "" {
		return speech.Options{}, nil, fmt.Errorf("replicate: speech: model %q requires Options.Voice", s.defaultOptions.Model)
	}
	apiReq, err := s.inputSchema.newRequest(req.Options, req.Text)
	if err != nil {
		return speech.Options{}, nil, err
	}
	return req.Options, apiReq, nil
}

func (s *SpeechModel) response(ctx context.Context, effectiveOptions speech.Options, final *predictionResponse) (*speech.Response, error) {
	urls, err := s.predictions.outputURLs(final)
	if err != nil {
		return nil, err
	}
	if len(urls) != 1 {
		return nil, fmt.Errorf("%w: replicate: speech output names %d files", speech.ErrInvalidResponse, len(urls))
	}

	audio, contentType, err := s.predictions.download(ctx, urls[0])
	if err != nil {
		return nil, err
	}

	output, err := speech.NewOutput(contentType, audio, metadata.Map{})
	if err != nil {
		return nil, err
	}

	createdAt, err := final.createdAt()
	if err != nil {
		return nil, fmt.Errorf("%w: replicate: %w", speech.ErrInvalidResponse, err)
	}
	meta := &speech.ResponseMetadata{Model: effectiveOptions.Model, CreatedAt: createdAt}
	if err := meta.Extra.Set(SpeechResponseExtensionKey, final); err != nil {
		return nil, err
	}
	return speech.NewResponse(output, meta)
}
