package deepgram

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"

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
		return errors.New("deepgram: APIKey is required")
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
		return nil, fmt.Errorf("deepgram: HTTP client: %w", err)
	}
	client.SetHeader(headerAuthorization, authorizationTokenPrefix+config.APIKey)

	return &api{http: client}, nil
}

type listenResponse struct {
	Results struct {
		Channels []struct {
			Alternatives []struct {
				Transcript *string `json:"transcript"`
			} `json:"alternatives"`
		} `json:"channels"`
	} `json:"results"`
	Raw json.RawMessage `json:"-"`
}

func (a *api) listen(ctx context.Context, audio []byte, contentType string, query url.Values, maxBytes int64) (*listenResponse, error) {
	request := a.http.R().
		SetContext(ctx).
		SetHeader(headerContentType, cmp.Or(contentType, mediaTypeBinary)).
		SetHeader(headerAccept, mediaTypeJSON).
		SetQueryParamsFromValues(query).
		SetBody(audio)
	raw, _, err := restapi.Read(request, http.MethodPost, pathListen, maxBytes)
	if err != nil {
		return nil, fmt.Errorf("deepgram: request failed: %w", err)
	}
	out, err := restapi.Decode[listenResponse](raw, transcription.ErrInvalidResponse)
	if err != nil {
		return nil, fmt.Errorf("deepgram: %w", err)
	}
	out.Raw = raw
	return out, nil
}

type speakRequest struct {
	Text string `json:"text"`
}

func (a *api) speakStream(ctx context.Context, text string, query url.Values) (*http.Response, error) {
	request := a.http.R().
		SetContext(ctx).
		SetHeader(headerAccept, mediaTypeAudio).
		SetQueryParamsFromValues(query).
		SetBody(speakRequest{Text: text})
	response, err := restapi.Open(request, http.MethodPost, pathSpeak)
	if err != nil {
		return nil, fmt.Errorf("deepgram: stream: %w", err)
	}
	return response, nil
}
