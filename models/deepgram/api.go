package deepgram

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"

	"github.com/go-resty/resty/v2"

	"github.com/Tangerg/scope/core/transcription"
	"github.com/Tangerg/scope/httpguard"
	"github.com/Tangerg/scope/httpguard/restapi"
)

type apiConfig struct {
	APIKey           string
	BaseURL          string
	HTTPClient       *http.Client
	MaxResponseBytes int64
}

func (a apiConfig) validate() error {
	if a.APIKey == "" {
		return errors.New("deepgram: APIKey is required")
	}
	if a.MaxResponseBytes < 0 {
		return errors.New("deepgram: MaxResponseBytes must not be negative")
	}
	if a.MaxResponseBytes > math.MaxInt {
		return errors.New("deepgram: MaxResponseBytes exceeds the HTTP adapter's integer capacity")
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
	client, err := restapi.New(ctx, restapi.Config{
		HTTPClient:       config.HTTPClient,
		BaseURL:          baseURL,
		MaxResponseBytes: int(config.MaxResponseBytes),
	})
	if err != nil {
		return nil, fmt.Errorf("deepgram: HTTP client: %w", err)
	}
	client.SetHeader(headerAuthorization, authorizationTokenPrefix+config.APIKey)

	return &api{http: client}, nil
}

type listenResponse struct {
	Metadata struct {
		RequestID string   `json:"request_id"`
		Channels  *int     `json:"channels"`
		Duration  *float64 `json:"duration"`
	} `json:"metadata"`
	Results struct {
		Channels []struct {
			Alternatives []struct {
				Transcript *string           `json:"transcript"`
				Confidence *float64          `json:"confidence"`
				Words      []json.RawMessage `json:"words"`
			} `json:"alternatives"`
		} `json:"channels"`
		Utterances []json.RawMessage `json:"utterances"`
	} `json:"results"`
	Raw json.RawMessage `json:"-"`
}

func (a *api) listen(ctx context.Context, audio []byte, contentType string, query url.Values) (*listenResponse, error) {
	if len(audio) == 0 {
		return nil, errors.New("deepgram: transcription audio must not be empty")
	}

	request := a.http.R().
		SetContext(ctx).
		SetHeader(headerContentType, cmp.Or(contentType, mediaTypeBinary)).
		SetQueryParamsFromValues(query).
		SetBody(audio)
	out, raw, err := restapi.Exchange[listenResponse](request, http.MethodPost, pathListen, transcription.ErrInvalidResponse)
	if err != nil {
		return nil, fmt.Errorf("deepgram: request failed: %w", err)
	}
	out.Raw = raw
	return out, nil
}

type speakRequest struct {
	Text string `json:"text"`
}

func (a *api) speakStream(ctx context.Context, text string, query url.Values) (io.ReadCloser, http.Header, error) {
	if text == "" {
		return nil, nil, errors.New("deepgram: speech text must not be empty")
	}

	resp, err := a.http.R().
		SetContext(ctx).
		SetHeader(headerContentType, mediaTypeJSON).
		SetHeader(headerAccept, mediaTypeAudio).
		SetQueryParamsFromValues(query).
		SetBody(speakRequest{Text: text}).
		SetDoNotParseResponse(true).
		Post(pathSpeak)
	if err != nil {
		return nil, nil, fmt.Errorf("deepgram: request failed: %w", err)
	}
	if !resp.IsSuccess() {
		if body := resp.RawBody(); body != nil {
			_ = body.Close()
		}
		return nil, nil, fmt.Errorf("deepgram: stream: %w", httpguard.NewResponseError(resp.StatusCode(), resp.Header()))
	}
	if resp.RawBody() == nil {
		return nil, nil, errors.New("deepgram: speech response has no body")
	}
	return resp.RawBody(), resp.Header(), nil
}
