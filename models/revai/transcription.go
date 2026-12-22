package revai

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/transcription"
)

type TranscriptionModelConfig struct {
	APIKey         string
	DefaultOptions transcription.Options
	BaseURL        string
	HTTPClient     *http.Client
	// Polling bounds the wait for the async Rev.ai job; zero fields
	// select DefaultPollInterval and DefaultPollTimeout.
	Polling invocation.Polling
}

func (t TranscriptionModelConfig) apiConfig() apiConfig {
	return apiConfig{APIKey: t.APIKey, BaseURL: t.BaseURL, HTTPClient: t.HTTPClient}
}

func (t TranscriptionModelConfig) Validate() error {
	if err := t.apiConfig().validate(); err != nil {
		return err
	}
	if t.DefaultOptions.Model == "" {
		return errors.New("revai: DefaultOptions.Model is required")
	}
	if err := t.DefaultOptions.Validate(); err != nil {
		return err
	}
	if err := t.Polling.Validate(); err != nil {
		return fmt.Errorf("revai: Polling: %w", err)
	}
	_, err := mapJobOptions(t.DefaultOptions)
	return err
}

var _ transcription.Model = (*TranscriptionModel)(nil)

// TranscriptionModel wraps Rev AI's async transcription flow.
// Rev is async-only: Call submits the audio, polls /jobs/{id} until
// "transcribed", then fetches the plain-text transcript.
//
// Language and transcriber selection use transcription.Options.Language and
// transcription.Options.Model (ModelMachine or ModelHuman). Diarization, custom
// vocabularies, and profanity filtering use Options.Extensions under
// RequestExtensionKey.
// Audio.Source alone chooses the media location. URI sources use source_config.url;
// the native source_config extension may supply auth_headers only, for URI audio.
type TranscriptionModel struct {
	api            *api
	defaultOptions transcription.Options
	polling        invocation.Polling
}

func NewTranscriptionModel(ctx context.Context, config TranscriptionModelConfig) (*TranscriptionModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	api, err := newAPI(ctx, config.apiConfig())
	if err != nil {
		return nil, err
	}
	return &TranscriptionModel{api: api, defaultOptions: config.DefaultOptions.Clone(), polling: config.Polling.Or(invocation.Polling{Interval: DefaultPollInterval, Timeout: DefaultPollTimeout})}, nil
}

func (t *TranscriptionModel) Call(ctx context.Context, req *transcription.Request) (*transcription.Response, error) {
	if err := req.Validate(); err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	options, err := t.defaultOptions.Resolve(req.Options)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	request, err := mapJobOptions(options)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	var submitted *job
	if req.Audio.Source.Kind == media.SourceURI {
		request.SourceConfig = &sourceConfig{URL: req.Audio.Source.URI}
		if native := request.jobOptions.SourceConfig; native != nil {
			request.SourceConfig.sourceOptions = *native
		}
		submitted, err = t.api.submitURL(ctx, *request)
	} else {
		if request.jobOptions.SourceConfig != nil {
			return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: errors.New("revai: source_config requires URI audio")}
		}
		audio, audioErr := req.Audio.Bytes()
		if audioErr != nil {
			return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: audioErr}
		}
		submitted, err = t.api.upload(ctx, audio, req.Audio.MIME, *request)
	}
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err}
	}
	final, err := t.pollUntilDone(ctx, submitted.ID)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err}
	}
	if final.Status == jobStatusFailed {
		return nil, &invocation.Failure{Kind: invocation.FailureFailed, Cause: fmt.Errorf("revai: transcription failed: %s", final.FailureReason)}
	}
	text, err := t.api.getTranscriptText(ctx, final.ID)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err}
	}
	return newResponse(final, text, request.Transcriber)
}

func mapJobOptions(options transcription.Options) (*jobRequest, error) {
	if options.Model != ModelMachine && options.Model != ModelHuman {
		return nil, fmt.Errorf("revai: transcription model must be %q or %q, got %q", ModelMachine, ModelHuman, options.Model)
	}
	native, _, err := options.Extensions.Decode[jobOptions](RequestExtensionKey)
	if err != nil {
		return nil, err
	}
	return &jobRequest{Language: options.Language, Transcriber: options.Model, jobOptions: native}, nil
}

func newResponse(final *job, text, transcriber string) (*transcription.Response, error) {
	var outputMetadata metadata.Map
	if final.Language != "" {
		if err := outputMetadata.Set(metadataLanguage, final.Language); err != nil {
			return nil, err
		}
	}
	if final.DurationSeconds > 0 {
		if err := outputMetadata.Set(metadataDurationSeconds, final.DurationSeconds); err != nil {
			return nil, err
		}
	}
	output, err := transcription.NewOutput(text, outputMetadata)
	if err != nil {
		return nil, err
	}
	meta := &transcription.ResponseMetadata{Model: transcriber}
	if err := meta.Extra.Set(metadataJobID, final.ID); err != nil {
		return nil, err
	}
	if err := meta.Extra.Set(ResponseExtensionKey, final); err != nil {
		return nil, err
	}
	return transcription.NewResponse(output, meta)
}

func (t *TranscriptionModel) pollUntilDone(ctx context.Context, id string) (*job, error) {
	return t.polling.Poll(ctx, func(ctx context.Context) (*job, bool, error) {
		resp, err := t.api.getJob(ctx, id)
		if err != nil {
			return nil, false, err
		}
		switch resp.Status {
		case jobStatusTranscribed, jobStatusFailed:
			return resp, true, nil
		case jobStatusInProgress:
			return resp, false, nil
		default:
			return nil, false, fmt.Errorf("%w: revai: job %s reports unrecognized status %q", transcription.ErrInvalidResponse, id, resp.Status)
		}
	})
}
