package deepgram

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/transcription"
)

type TranscriptionModelConfig struct {
	APIKey           string
	DefaultOptions   transcription.Options
	BaseURL          string
	HTTPClient       *http.Client
	MaxResponseBytes int64
}

func (t TranscriptionModelConfig) apiConfig() apiConfig {
	return apiConfig{
		APIKey:           t.APIKey,
		BaseURL:          t.BaseURL,
		HTTPClient:       t.HTTPClient,
		MaxResponseBytes: t.MaxResponseBytes,
	}
}

func (t TranscriptionModelConfig) Validate() error {
	if err := t.validateDefaults(); err != nil {
		return err
	}
	return t.apiConfig().validate()
}

func (t TranscriptionModelConfig) validateDefaults() error {
	if err := t.DefaultOptions.Validate(); err != nil {
		return err
	}
	_, err := mapTranscriptionOptions(t.DefaultOptions)
	return err
}

var _ transcription.Model = (*TranscriptionModel)(nil)

// TranscriptionModel wraps Deepgram's /v1/listen synchronous
// transcription endpoint. Supported models include "nova-3" (latest),
// "nova-2", "enhanced", "base". Diarization, smart_format, punctuation
// and provider query options use official JSON keys under
// TranscriptionRequestExtensionKey. Core owns model and language.
//
// The returned [transcription.Output] holds the merged transcript of
// channel 0 / alternative 0; per-word + per-utterance breakdown is
// stashed on the output metadata so callers needing diarization or
// timestamps can dig in.
type TranscriptionModel struct {
	api            *api
	defaultOptions transcription.Options
}

func NewTranscriptionModel(ctx context.Context, config TranscriptionModelConfig) (*TranscriptionModel, error) {
	if err := config.validateDefaults(); err != nil {
		return nil, err
	}

	api, err := newAPI(ctx, config.apiConfig())
	if err != nil {
		return nil, err
	}

	return &TranscriptionModel{
		api:            api,
		defaultOptions: config.DefaultOptions.Clone(),
	}, nil
}

func (t *TranscriptionModel) Call(ctx context.Context, req *transcription.Request) (*transcription.Response, error) {
	if err := req.Validate(); err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	options, err := t.defaultOptions.Resolve(req.Options)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	query, err := mapTranscriptionOptions(options)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	audio, err := req.Audio.Bytes()
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	apiResp, err := t.api.listen(ctx, audio, req.Audio.MIME, query)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err}
	}
	return newTranscriptionResponse(apiResp, options.Model)
}

// transcriptionOptions are the listen parameters Core has no option for.
type transcriptionOptions struct {
	Tier           string     `json:"tier,omitempty"`
	Version        string     `json:"version,omitempty"`
	Punctuate      *bool      `json:"punctuate,omitzero"`
	SmartFormat    *bool      `json:"smart_format,omitzero"`
	Diarize        *bool      `json:"diarize,omitzero"`
	Numerals       *bool      `json:"numerals,omitzero"`
	Paragraphs     *bool      `json:"paragraphs,omitzero"`
	Utterances     *bool      `json:"utterances,omitzero"`
	Topics         *bool      `json:"topics,omitzero"`
	Sentiment      *bool      `json:"sentiment,omitzero"`
	Intents        *bool      `json:"intents,omitzero"`
	DetectEntities *bool      `json:"detect_entities,omitzero"`
	DetectLanguage *bool      `json:"detect_language,omitzero"`
	Summarize      string     `json:"summarize,omitempty"`
	Redact         []string   `json:"redact,omitzero"`
	Keyterms       []string   `json:"keyterm,omitzero"`
	Extra          url.Values `json:"extra,omitzero"`
}

func mapTranscriptionOptions(options transcription.Options) (url.Values, error) {
	native, _, err := options.Extensions.Decode[transcriptionOptions](TranscriptionRequestExtensionKey)
	if err != nil {
		return nil, err
	}
	if native.Summarize == summaryVersion1 {
		return nil, errors.New("deepgram: summarize=v1 is deprecated; use true or v2")
	}
	return encodeQuery([]queryParameter{
		stringParameter(fieldModel, options.Model),
		stringParameter(fieldLanguage, options.Language),
		stringParameter(fieldTier, native.Tier),
		stringParameter(fieldVersion, native.Version),
		stringParameter(fieldSummarize, native.Summarize),
		boolParameter(fieldPunctuate, native.Punctuate),
		boolParameter(fieldSmartFormat, native.SmartFormat),
		boolParameter(fieldDiarize, native.Diarize),
		boolParameter(fieldNumerals, native.Numerals),
		boolParameter(fieldParagraphs, native.Paragraphs),
		boolParameter(fieldUtterances, native.Utterances),
		boolParameter(fieldTopics, native.Topics),
		boolParameter(fieldSentiment, native.Sentiment),
		boolParameter(fieldIntents, native.Intents),
		boolParameter(fieldDetectEntities, native.DetectEntities),
		boolParameter(fieldDetectLanguage, native.DetectLanguage),
		{name: fieldRedact, values: native.Redact},
		{name: fieldKeyterm, values: native.Keyterms},
	}, native.Extra)
}

// newTranscriptionResponse projects the first alternative of the first
// channel; its confidence, words and the utterances become output metadata.
func newTranscriptionResponse(apiResp *listenResponse, model string) (*transcription.Response, error) {
	if len(apiResp.Results.Channels) == 0 || len(apiResp.Results.Channels[0].Alternatives) == 0 {
		return nil, fmt.Errorf("%w: deepgram: response has no transcript alternatives", transcription.ErrInvalidResponse)
	}
	alt := apiResp.Results.Channels[0].Alternatives[0]
	if alt.Transcript == nil {
		return nil, fmt.Errorf("%w: deepgram: transcription requires transcript", transcription.ErrInvalidResponse)
	}
	var outputMetadata metadata.Map
	if alt.Confidence != nil {
		if err := outputMetadata.Set(metadataConfidence, *alt.Confidence); err != nil {
			return nil, err
		}
	}
	if alt.Words != nil {
		if err := outputMetadata.Set(metadataWords, alt.Words); err != nil {
			return nil, err
		}
	}
	if len(apiResp.Results.Utterances) > 0 {
		if err := outputMetadata.Set(metadataUtterances, apiResp.Results.Utterances); err != nil {
			return nil, err
		}
	}
	output, err := transcription.NewOutput(*alt.Transcript, outputMetadata)
	if err != nil {
		return nil, err
	}
	meta := &transcription.ResponseMetadata{Model: model}
	if err := meta.Extra.Set(metadataRequestID, apiResp.Metadata.RequestID); err != nil {
		return nil, err
	}
	if apiResp.Metadata.Duration != nil {
		if err := meta.Extra.Set(metadataDurationSeconds, *apiResp.Metadata.Duration); err != nil {
			return nil, err
		}
	}
	if apiResp.Metadata.Channels != nil {
		if err := meta.Extra.Set(metadataChannels, *apiResp.Metadata.Channels); err != nil {
			return nil, err
		}
	}
	if err := meta.Extra.Set(TranscriptionResponseExtensionKey, apiResp.Raw); err != nil {
		return nil, err
	}
	return transcription.NewResponse(output, meta)
}
