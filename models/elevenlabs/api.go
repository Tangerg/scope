package elevenlabs

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/go-resty/resty/v2"

	"github.com/Tangerg/scope/core/transcription"
	"github.com/Tangerg/scope/httpguard"
	"github.com/Tangerg/scope/httpguard/restapi"
)

type apiConfig struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
}

func (a apiConfig) validate() error {
	if a.APIKey == "" {
		return errors.New("elevenlabs: APIKey is required")
	}
	return nil
}

type api struct {
	http *resty.Client
}

func newAPI(ctx context.Context, config apiConfig) (*api, error) {
	if err := config.validate(); err != nil {
		return nil, err
	}

	baseURL := cmp.Or(config.BaseURL, DefaultBaseURL)
	client, err := restapi.New(ctx, httpguard.Config{HTTPClient: config.HTTPClient, BaseURL: baseURL})
	if err != nil {
		return nil, err
	}
	client.SetHeader("xi-api-key", config.APIKey).
		SetHeader("Accept", "audio/*")

	return &api{http: client}, nil
}

type ttsRequest struct {
	Voice        string
	OutputFormat string
	Query        ttsQueryOptions
	Body         ttsBody
}

type speechOptions struct {
	ttsBodyOptions
	ttsQueryOptions
}

type ttsQueryOptions struct {
	EnableLogging            *bool `json:"enable_logging,omitzero"`
	OptimizeStreamingLatency *int  `json:"optimize_streaming_latency,omitzero"`
}

type ttsBody struct {
	Text          string        `json:"text"`
	ModelID       string        `json:"model_id,omitempty"`
	VoiceSettings voiceSettings `json:"voice_settings,omitempty"`
	ttsBodyOptions
}

type ttsBodyOptions struct {
	LanguageCode                    string                           `json:"language_code,omitempty"`
	VoiceSettings                   voiceOptions                     `json:"voice_settings,omitempty"`
	Seed                            *int64                           `json:"seed,omitzero"`
	PreviousText                    string                           `json:"previous_text,omitempty"`
	NextText                        string                           `json:"next_text,omitempty"`
	PreviousRequestIDs              []string                         `json:"previous_request_ids,omitzero"`
	NextRequestIDs                  []string                         `json:"next_request_ids,omitzero"`
	ApplyTextNormalization          string                           `json:"apply_text_normalization,omitempty"`
	ApplyLanguageTextNormalization  *bool                            `json:"apply_language_text_normalization,omitzero"`
	PronunciationDictionaryLocators []pronunciationDictionaryLocator `json:"pronunciation_dictionary_locators,omitzero"`
}

type pronunciationDictionaryLocator struct {
	PronunciationDictionaryID string `json:"pronunciation_dictionary_id"`
	VersionID                 string `json:"version_id,omitempty"`
}

type voiceSettings struct {
	Speed float64 `json:"speed,omitzero"`
	voiceOptions
}

type voiceOptions struct {
	Stability       *float64 `json:"stability,omitzero"`
	SimilarityBoost *float64 `json:"similarity_boost,omitzero"`
	Style           *float64 `json:"style,omitzero"`
	UseSpeakerBoost *bool    `json:"use_speaker_boost,omitzero"`
	CloneStrength   *float64 `json:"clone_strength,omitzero"`
}

func (a *api) textToSpeechStream(ctx context.Context, request *ttsRequest) (*http.Response, error) {
	response, err := restapi.Open(a.buildAudioRequest(ctx, request), http.MethodPost, "/text-to-speech/"+httpguard.PathSegment(request.Voice)+"/stream")
	if err != nil {
		return nil, fmt.Errorf("elevenlabs: stream: %w", err)
	}
	return response, nil
}

func (a *api) buildAudioRequest(ctx context.Context, request *ttsRequest) *resty.Request {
	req := a.http.R().
		SetContext(ctx).
		SetBody(&request.Body)
	if request.OutputFormat != "" {
		req.SetQueryParam("output_format", request.OutputFormat)
	}
	if request.Query.EnableLogging != nil {
		req.SetQueryParam("enable_logging", strconv.FormatBool(*request.Query.EnableLogging))
	}
	if request.Query.OptimizeStreamingLatency != nil {
		req.SetQueryParam("optimize_streaming_latency", strconv.Itoa(*request.Query.OptimizeStreamingLatency))
	}
	return req
}

type transcriptionRequest struct {
	ModelID      string
	LanguageCode string
	transcriptionOptions
}

type transcriptionOptions struct {
	SecondaryLanguageCodes []string `json:"secondary_language_codes,omitzero"`
	NumbersFormat          string   `json:"numbers_format,omitempty"`
	Diarize                *bool    `json:"diarize,omitzero"`
	NumSpeakers            *int     `json:"num_speakers,omitzero"`
	TagAudioEvents         *bool    `json:"tag_audio_events,omitzero"`
	TimestampsGranularity  string   `json:"timestamps_granularity,omitempty"`
	DiarizationThreshold   *float64 `json:"diarization_threshold,omitzero"`
	FileFormat             string   `json:"file_format,omitempty"`
	Temperature            *float64 `json:"temperature,omitzero"`
	Seed                   *int     `json:"seed,omitzero"`
	NoVerbatim             *bool    `json:"no_verbatim,omitzero"`
	UseSpeakerLibrary      *bool    `json:"use_speaker_library,omitzero"`
	DetectSpeakerRoles     *bool    `json:"detect_speaker_roles,omitzero"`
	Keyterms               []string `json:"keyterms,omitzero"`
}

func (t *transcriptionRequest) form(audio []byte, mimeType string) restapi.Form {
	form := restapi.Form{{Name: "file", FileName: "audio", ContentType: cmp.Or(mimeType, "application/octet-stream"), Data: audio}}
	if t.ModelID != "" {
		form.Text("model_id", t.ModelID)
	}
	if t.LanguageCode != "" {
		form.Text("language_code", t.LanguageCode)
	}
	for _, code := range t.SecondaryLanguageCodes {
		form.Text("secondary_language_codes", code)
	}
	if t.NumbersFormat != "" {
		form.Text("numbers_format", t.NumbersFormat)
	}
	if t.Diarize != nil {
		form.Text("diarize", strconv.FormatBool(*t.Diarize))
	}
	if t.NumSpeakers != nil {
		form.Text("num_speakers", strconv.Itoa(*t.NumSpeakers))
	}
	if t.TagAudioEvents != nil {
		form.Text("tag_audio_events", strconv.FormatBool(*t.TagAudioEvents))
	}
	if t.TimestampsGranularity != "" {
		form.Text("timestamps_granularity", t.TimestampsGranularity)
	}
	if t.DiarizationThreshold != nil {
		form.Text("diarization_threshold", strconv.FormatFloat(*t.DiarizationThreshold, 'f', -1, 64))
	}
	if t.FileFormat != "" {
		form.Text("file_format", t.FileFormat)
	}
	if t.Temperature != nil {
		form.Text("temperature", strconv.FormatFloat(*t.Temperature, 'f', -1, 64))
	}
	if t.Seed != nil {
		form.Text("seed", strconv.Itoa(*t.Seed))
	}
	if t.NoVerbatim != nil {
		form.Text("no_verbatim", strconv.FormatBool(*t.NoVerbatim))
	}
	if t.UseSpeakerLibrary != nil {
		form.Text("use_speaker_library", strconv.FormatBool(*t.UseSpeakerLibrary))
	}
	if t.DetectSpeakerRoles != nil {
		form.Text("detect_speaker_roles", strconv.FormatBool(*t.DetectSpeakerRoles))
	}
	for _, keyterm := range t.Keyterms {
		form.Text("keyterms", keyterm)
	}
	return form
}

type transcriptionResponse struct {
	Text *string         `json:"text"`
	Raw  json.RawMessage `json:"-"`
}

func (a *api) transcription(ctx context.Context, audio []byte, mimeType string, req *transcriptionRequest) (*transcriptionResponse, error) {
	r := a.http.R().SetContext(ctx).SetBody(req.form(audio, mimeType))
	out, raw, err := restapi.Exchange[transcriptionResponse](r, http.MethodPost, "/speech-to-text", transcription.ErrInvalidResponse)
	if err != nil {
		return nil, fmt.Errorf("elevenlabs: request failed: %w", err)
	}
	out.Raw = raw
	return out, nil
}
