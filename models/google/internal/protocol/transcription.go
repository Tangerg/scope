package protocol

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"google.golang.org/genai"

	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/transcription"
)

type TranscriptionModelConfig struct {
	Provider       string
	Client         ClientConfig
	DefaultOptions transcription.Options
}

func (t TranscriptionModelConfig) Validate() error {
	if err := validateBinding(t.Provider, t.Client); err != nil {
		return err
	}
	if err := t.DefaultOptions.Validate(); err != nil {
		return err
	}
	_, err := mapTranscriptionOptions(t.Provider, t.DefaultOptions)
	return err
}

var _ transcription.Model = (*TranscriptionModel)(nil)

type TranscriptionModel struct {
	client         *GenerationClient
	provider       string
	defaultOptions transcription.Options
}

func NewTranscriptionModel(ctx context.Context, config TranscriptionModelConfig) (*TranscriptionModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}

	client, err := NewGenerationClient(ctx, config.Client, transcription.ErrInvalidResponse)
	if err != nil {
		return nil, err
	}

	return &TranscriptionModel{
		client:         client,
		provider:       config.Provider,
		defaultOptions: config.DefaultOptions.Clone(),
	}, nil
}

func (t *TranscriptionModel) Call(ctx context.Context, req *transcription.Request) (*transcription.Response, error) {
	modelName, contents, config, err := t.buildRequest(req)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}

	apiResp, err := t.client.GenerateContent(ctx, modelName, contents, config)
	if err != nil {
		return nil, err
	}

	return t.buildResponse(apiResp)
}

func (t *TranscriptionModel) buildRequest(req *transcription.Request) (string, []*genai.Content, *genai.GenerateContentConfig, error) {
	req, err := req.Resolve(t.defaultOptions)
	if err != nil {
		return "", nil, nil, err
	}
	config, err := mapTranscriptionOptions(t.provider, req.Options)
	if err != nil {
		return "", nil, nil, err
	}
	audio, err := mapProtocolMedia(t.provider, req.Audio)
	if err != nil {
		return "", nil, nil, err
	}
	contents := []*genai.Content{genai.NewContentFromParts([]*genai.Part{audio}, genai.RoleUser)}
	return req.Options.Model, contents, config, nil
}

func mapTranscriptionOptions(provider string, options transcription.Options) (*genai.GenerateContentConfig, error) {
	config, _, err := decodeSingleCandidateConfig(options.Extensions, protocolKey(provider, TranscriptionRequestExtensionSuffix))
	if err != nil || options.Language == "" {
		return config, err
	}
	if config.AudioTranscriptionConfig == nil {
		config.AudioTranscriptionConfig = &genai.AudioTranscriptionConfig{}
	}
	if config.AudioTranscriptionConfig.LanguageCodes != nil {
		return nil, fmt.Errorf("google: transcription: native languageCodes with Core Language: %w", metadata.ErrCoreOwnedField)
	}
	config.AudioTranscriptionConfig.LanguageCodes = []string{options.Language}
	return config, nil
}

func (t *TranscriptionModel) buildResponse(apiResp *genai.GenerateContentResponse) (*transcription.Response, error) {
	if err := validateProtocolCompletion(apiResp); err != nil {
		return nil, fmt.Errorf("google: transcription: %w", GenerationFailure(transcription.ErrInvalidResponse, err))
	}
	if apiResp.Candidates[0].Content == nil {
		return nil, fmt.Errorf("google: transcription: %w: candidate has no content", transcription.ErrInvalidResponse)
	}
	for index, part := range apiResp.Candidates[0].Content.Parts {
		if err := validateGenerationPart(part); err != nil {
			return nil, fmt.Errorf("google: transcription: %w: content.parts[%d]: %w", transcription.ErrInvalidResponse, index, err)
		}
	}

	text, err := transcript(apiResp.SDKHTTPResponse.Body)
	if err != nil {
		return nil, fmt.Errorf("google: transcription: %w: %w", transcription.ErrInvalidResponse, err)
	}
	output, err := transcription.NewOutput(text, metadata.Map{})
	if err != nil {
		return nil, err
	}

	meta := &transcription.ResponseMetadata{Model: apiResp.ModelVersion}
	if err := PreserveNativeResponse(&meta.Extra, protocolKey(t.provider, TranscriptionResponseExtensionSuffix), apiResp); err != nil {
		return nil, err
	}

	return transcription.NewResponse(output, meta)
}

// The SDK does not tell an empty text from an absent one.
func transcript(body string) (string, error) {
	var response struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text          *string `json:"text"`
					Thought       bool    `json:"thought"`
					Transcription *struct {
						Text string `json:"text"`
					} `json:"audioTranscription"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := jsonv2.Unmarshal([]byte(body), &response); err != nil {
		return "", fmt.Errorf("decode transcript: %w", err)
	}
	var text strings.Builder
	reported := false
	for _, candidate := range response.Candidates {
		for _, part := range candidate.Content.Parts {
			switch {
			case part.Thought:
			case part.Text != nil:
				reported = true
				text.WriteString(*part.Text)
			case part.Transcription != nil:
				reported = true
				if text.Len() > 0 && part.Transcription.Text != "" {
					text.WriteByte(' ')
				}
				text.WriteString(part.Transcription.Text)
			}
		}
	}
	if !reported {
		return "", errors.New("response contains no transcript")
	}
	return text.String(), nil
}
