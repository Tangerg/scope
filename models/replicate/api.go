package replicate

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/go-resty/resty/v2"

	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/httpguard"
	"github.com/Tangerg/scope/httpguard/restapi"
)

const defaultMaxOutputBytes = 32 << 20

type apiConfig struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
}

func (a apiConfig) validate() error {
	if a.APIKey == "" {
		return errors.New("replicate: APIKey is required")
	}
	return nil
}

type api struct {
	http     *resty.Client
	download *resty.Client
}

type predictionRunner struct {
	api             *api
	polling         invocation.Polling
	output          FileOutputKind
	invalidResponse error
}

func (p predictionRunner) run(ctx context.Context, request *predictionRequest) (*predictionResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	submitted, err := p.api.createPrediction(ctx, request, p.invalidResponse)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err}
	}
	if submitted.ID == "" {
		return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: fmt.Errorf("%w: replicate: submitted prediction requires id", p.invalidResponse)}
	}
	response, err := p.poll(ctx, submitted)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err}
	}
	if response.Status != predictionStatusSucceeded {
		message := cmp.Or(response.Error, string(response.Status))
		return nil, &invocation.Failure{Kind: invocation.FailureFailed, Cause: fmt.Errorf("replicate: generation %s: %s", response.Status, message)}
	}
	return response, nil
}

// poll returns a prediction that was already terminal on submission
// without fetching it again.
func (p predictionRunner) poll(ctx context.Context, submitted *predictionResponse) (*predictionResponse, error) {
	if terminal, err := predictionTerminal(submitted); err != nil || terminal {
		return submitted, err
	}
	return p.polling.Poll(ctx, func(ctx context.Context) (*predictionResponse, bool, error) {
		response, err := p.api.getPrediction(ctx, submitted.ID, p.invalidResponse)
		if err != nil {
			return nil, false, err
		}
		if response.ID != submitted.ID {
			return nil, false, fmt.Errorf("%w: replicate: polled prediction id %q differs from submitted id %q", p.invalidResponse, response.ID, submitted.ID)
		}
		terminal, err := predictionTerminal(response)
		return response, terminal, err
	})
}

// outputURLs returns the files a finished prediction names.
func (p predictionRunner) outputURLs(response *predictionResponse) ([]string, error) {
	urls, err := p.output.urls(response.Output)
	if err != nil {
		return nil, fmt.Errorf("%w: replicate: %w", p.invalidResponse, err)
	}
	return urls, nil
}

// download returns one output file and its declared content type. The delivery
// client authorizes the URL and decides whether the token may follow it.
func (p predictionRunner) download(ctx context.Context, outputURL string) ([]byte, string, error) {
	body, header, err := restapi.Read(p.api.download.R().SetContext(ctx), http.MethodGet, outputURL, defaultMaxOutputBytes)
	if err != nil {
		return nil, "", fmt.Errorf("replicate: download output: %w", err)
	}
	if len(body) == 0 {
		return nil, "", fmt.Errorf("%w: replicate: downloaded output is empty", p.invalidResponse)
	}
	return body, header.Get(headerContentType), nil
}

func predictionTerminal(response *predictionResponse) (bool, error) {
	switch response.Status {
	case predictionStatusSucceeded, predictionStatusFailed, predictionStatusCanceled, predictionStatusAborted:
		return true, nil
	case predictionStatusStarting, predictionStatusProcessing:
		return false, nil
	default:
		return false, fmt.Errorf("replicate: prediction %s reports unrecognized status %q", response.ID, response.Status)
	}
}

func newAPI(ctx context.Context, config apiConfig) (*api, error) {
	if err := config.validate(); err != nil {
		return nil, err
	}
	baseURL := cmp.Or(config.BaseURL, DefaultBaseURL)
	client, err := restapi.New(ctx, httpguard.Config{HTTPClient: config.HTTPClient, BaseURL: baseURL})
	if err != nil {
		return nil, fmt.Errorf("replicate: HTTP client: %w", err)
	}
	endpoint, err := httpguard.ParseBaseURL(baseURL)
	if err != nil {
		return nil, fmt.Errorf("replicate: BaseURL: %w", err)
	}
	origin := endpoint.Origin()
	downloads, err := httpguard.NewDeliveryClient(httpguard.DeliveryConfig{
		HTTPClient:  config.HTTPClient,
		Destination: httpguard.Namespace{Origins: httpguard.Origins{origin}, Domain: deliveryDomain},
		// The API serves its own files, so only its origin keeps the token.
		CredentialOrigin: origin,
	})
	if err != nil {
		return nil, err
	}
	return &api{
		http:     client.SetAuthToken(config.APIKey),
		download: resty.NewWithClient(downloads).SetAuthToken(config.APIKey),
	}, nil
}

type predictionRequest struct {
	Version modelReference `json:"version"`
	predictionOptions
}

// predictionOptions omits the version because the binding owns the model
// reference; an extension cannot select another one.
type predictionOptions struct {
	Input               metadata.Map `json:"input"`
	Webhook             string       `json:"webhook,omitempty"`
	WebhookEventsFilter []string     `json:"webhook_events_filter,omitzero"`
}

// newPredictionRequest binds Core's values to the input keys one schema names.
// A schema leaves a key empty when its model has no such input.
func newPredictionRequest(extensions metadata.Extensions, key, model string, inputs ...metadata.CoreField) (*predictionRequest, error) {
	native, _, err := extensions.Decode[predictionOptions](key)
	if err != nil {
		return nil, err
	}
	if err := native.validate(); err != nil {
		return nil, err
	}
	inputs = slices.DeleteFunc(inputs, func(input metadata.CoreField) bool { return input.Name == "" })
	if err := native.Input.SetCoreFields(inputs...); err != nil {
		return nil, fmt.Errorf("replicate: extension %q input: %w", key, err)
	}
	return &predictionRequest{Version: modelReference(model), predictionOptions: native}, nil
}

func (p predictionOptions) validate() error {
	if p.Webhook != "" {
		parsed, err := url.Parse(p.Webhook)
		if err != nil || parsed.Scheme != schemeHTTPS || parsed.Host == "" {
			return fmt.Errorf("replicate: webhook must be an absolute HTTPS URL: %q", p.Webhook)
		}
	}
	if len(p.WebhookEventsFilter) > 0 && p.Webhook == "" {
		return errors.New("replicate: webhook_events_filter requires webhook")
	}
	seenEvents := make(map[string]struct{}, len(p.WebhookEventsFilter))
	for index, event := range p.WebhookEventsFilter {
		switch event {
		case webhookEventStart, webhookEventOutput, webhookEventLogs, webhookEventCompleted:
		default:
			return fmt.Errorf("replicate: webhook_events_filter[%d]: unsupported event %q", index, event)
		}
		if _, duplicate := seenEvents[event]; duplicate {
			return fmt.Errorf("replicate: webhook_events_filter[%d]: duplicate event %q", index, event)
		}
		seenEvents[event] = struct{}{}
	}
	return nil
}

// predictionStatus enumerates the six statuses Replicate's prediction
// lifecycle documents. Only starting and processing are still running; the
// rest are end states.
type predictionStatus string

const (
	predictionStatusStarting   predictionStatus = "starting"
	predictionStatusProcessing predictionStatus = "processing"
	predictionStatusSucceeded  predictionStatus = "succeeded"
	predictionStatusFailed     predictionStatus = "failed"
	predictionStatusCanceled   predictionStatus = "canceled"

	// predictionStatusAborted is reached when "the prediction exceeded its
	// deadline before it could start running", so it is never charged and
	// never advances.
	predictionStatusAborted predictionStatus = "aborted"
)

// predictionResponse mirrors Replicate's prediction-job document. The bound
// [FileOutputKind] reads Output, whose shape each model version declares.
type predictionResponse struct {
	ID          string                     `json:"id"`
	Model       string                     `json:"model,omitempty"`
	Version     string                     `json:"version,omitempty"`
	Status      predictionStatus           `json:"status"`
	Input       map[string]json.RawMessage `json:"input,omitzero"`
	Output      json.RawMessage            `json:"output,omitzero"`
	Error       string                     `json:"error,omitempty"`
	Logs        string                     `json:"logs,omitempty"`
	CreatedAt   string                     `json:"created_at,omitempty"`
	StartedAt   string                     `json:"started_at,omitempty"`
	CompletedAt string                     `json:"completed_at,omitempty"`
	DataRemoved bool                       `json:"data_removed,omitzero"`
	Source      string                     `json:"source,omitempty"`
	URLs        struct {
		Get    string `json:"get"`
		Cancel string `json:"cancel"`
		Stream string `json:"stream,omitempty"`
	} `json:"urls"`
	Metrics struct {
		PredictTime float64 `json:"predict_time,omitzero"`
		TotalTime   float64 `json:"total_time,omitzero"`
	} `json:"metrics"`
}

// createdAt returns the zero time for a prediction that reports none.
func (p *predictionResponse) createdAt() (time.Time, error) {
	if p.CreatedAt == "" {
		return time.Time{}, nil
	}
	createdAt, err := time.Parse(time.RFC3339Nano, p.CreatedAt)
	if err != nil {
		return time.Time{}, fmt.Errorf("prediction created_at: %w", err)
	}
	return createdAt.UTC(), nil
}

func (a *api) createPrediction(ctx context.Context, request *predictionRequest, invalid error) (*predictionResponse, error) {
	out, _, err := restapi.Exchange[predictionResponse](a.http.R().SetContext(ctx).SetBody(request), http.MethodPost, pathPredictions, invalid)
	if err != nil {
		return nil, fmt.Errorf("replicate: submit failed: %w", err)
	}
	return out, nil
}

func (a *api) getPrediction(ctx context.Context, id string, invalid error) (*predictionResponse, error) {
	request := a.http.R().SetContext(ctx)
	out, _, err := restapi.Exchange[predictionResponse](request, http.MethodGet, pathPredictionPrefix+httpguard.PathSegment(id), invalid)
	if err != nil {
		return nil, fmt.Errorf("replicate: poll failed: %w", err)
	}
	return out, nil
}
