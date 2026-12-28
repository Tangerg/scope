package blackforestlabs

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/go-resty/resty/v2"

	"github.com/Tangerg/scope/core/image"
	"github.com/Tangerg/scope/httpguard"
	"github.com/Tangerg/scope/httpguard/restapi"
)

const (
	// BFL polls and delivers on hosts under its domain, and also delivers from
	// this storage account.
	providerDomain        = "bfl.ai"
	defaultOutputOrigin   = "https://bfldeliveryprod.blob.core.windows.net"
	defaultMaxOutputBytes = 32 << 20
	headerAPIKey          = "x-key"
	headerContentType     = "Content-Type"
)

type apiConfig struct {
	APIKey        string
	BaseURL       string
	HTTPClient    *http.Client
	OutputOrigins []string
}

func (a apiConfig) validate() error {
	if a.APIKey == "" {
		return errors.New("blackforestlabs: APIKey is required")
	}
	_, err := a.outputs()
	return err
}

func (a apiConfig) outputs() (httpguard.Namespace, error) {
	origins, err := httpguard.ParseOrigins(slices.Concat(a.OutputOrigins, []string{defaultOutputOrigin}))
	if err != nil {
		return httpguard.Namespace{}, fmt.Errorf("blackforestlabs: OutputOrigins: %w", err)
	}
	return httpguard.Namespace{Origins: origins, Domain: providerDomain}, nil
}

type api struct {
	http     *resty.Client
	download *resty.Client
	polling  httpguard.Namespace
	client   http.Client
	apiKey   string
}

func newAPI(ctx context.Context, config apiConfig) (*api, error) {
	if err := config.validate(); err != nil {
		return nil, err
	}
	baseURL := cmp.Or(config.BaseURL, DefaultBaseURL)
	endpoint, err := httpguard.ParseBaseURL(baseURL)
	if err != nil {
		return nil, fmt.Errorf("blackforestlabs: BaseURL: %w", err)
	}
	outputs, err := config.outputs()
	if err != nil {
		return nil, err
	}
	adapter := &api{
		polling: httpguard.Namespace{Origins: httpguard.Origins{endpoint.Origin()}, Domain: providerDomain},
		apiKey:  config.APIKey,
	}
	if config.HTTPClient != nil {
		adapter.client = *config.HTTPClient
	}
	adapter.http, err = adapter.credentialedClient(ctx, baseURL)
	if err != nil {
		return nil, err
	}
	downloads, err := httpguard.NewDeliveryClient(httpguard.DeliveryConfig{HTTPClient: &adapter.client, Destination: outputs, CredentialHeaders: []string{headerAPIKey}})
	if err != nil {
		return nil, err
	}
	adapter.download = resty.NewWithClient(downloads)
	return adapter, nil
}

// BFL answers with a polling URL on a regional host.
func (a *api) credentialedClient(ctx context.Context, endpoint string) (*resty.Client, error) {
	client, err := restapi.New(ctx, httpguard.Config{HTTPClient: &a.client, BaseURL: endpoint})
	if err != nil {
		return nil, err
	}
	return client.SetHeader(headerAPIKey, a.apiKey), nil
}

type generateRequest struct {
	Prompt       string `json:"prompt"`
	Width        *int64 `json:"width,omitzero"`
	Height       *int64 `json:"height,omitzero"`
	Seed         *int64 `json:"seed,omitzero"`
	OutputFormat string `json:"output_format,omitempty"`
	generateOptions
}

type generateOptions struct {
	Steps            *int            `json:"steps,omitzero"`
	Guidance         *float64        `json:"guidance,omitzero"`
	ImagePrompt      string          `json:"image_prompt,omitempty"`
	InputImage       string          `json:"input_image,omitempty"`
	InputImage2      string          `json:"input_image_2,omitempty"`
	InputImage3      string          `json:"input_image_3,omitempty"`
	InputImage4      string          `json:"input_image_4,omitempty"`
	InputImage5      string          `json:"input_image_5,omitempty"`
	InputImage6      string          `json:"input_image_6,omitempty"`
	InputImage7      string          `json:"input_image_7,omitempty"`
	InputImage8      string          `json:"input_image_8,omitempty"`
	Images           []string        `json:"images,omitzero"`
	Mask             string          `json:"mask,omitempty"`
	BoundingBoxes    json.RawMessage `json:"bounding_boxes,omitzero"`
	Grounding        json.RawMessage `json:"grounding,omitzero"`
	AspectRatio      string          `json:"aspect_ratio,omitempty"`
	Resolution       string          `json:"resolution,omitempty"`
	Mode             string          `json:"mode,omitempty"`
	PromptUpsampling *bool           `json:"prompt_upsampling,omitzero"`
	DisablePUP       bool            `json:"disable_pup,omitzero"`
	SafetyTolerance  *int            `json:"safety_tolerance,omitzero"`
	Raw              bool            `json:"raw,omitzero"`
	WebhookURL       string          `json:"webhook_url,omitempty"`
	WebhookSecret    string          `json:"webhook_secret,omitempty"`
}

type asyncResponse struct {
	ID         string `json:"id"`
	PollingURL string `json:"polling_url"`
	generationBilling
}

type generationBilling struct {
	Cost     *float64 `json:"cost,omitzero"`
	InputMP  *float64 `json:"input_mp,omitzero"`
	OutputMP *float64 `json:"output_mp,omitzero"`
}

type pollStatus string

const (
	pollStatusPending    pollStatus = "Pending"
	pollStatusReasoning  pollStatus = "Reasoning"
	pollStatusGenerating pollStatus = "Generating"

	pollStatusReady pollStatus = "Ready"

	pollStatusError            pollStatus = "Error"
	pollStatusRequestModerated pollStatus = "Request Moderated"
	pollStatusContentModerated pollStatus = "Content Moderated"
	pollStatusTaskNotFound     pollStatus = "Task not found"

	// BFL's reference does not list this status, but the polling loop in its
	// integration guide stops on it.
	pollStatusFailed pollStatus = "Failed"
)

type pollResult struct {
	ID       string                     `json:"id"`
	Status   pollStatus                 `json:"status"`
	Progress *float64                   `json:"progress,omitzero"`
	Details  map[string]json.RawMessage `json:"details,omitempty"`
	Preview  map[string]json.RawMessage `json:"preview,omitempty"`
	Result   struct {
		Sample   string              `json:"sample"`
		Prompt   string              `json:"prompt"`
		Seed     *int64              `json:"seed,omitzero"`
		Duration *generationDuration `json:"duration,omitzero"`
	} `json:"result"`
	generationBilling
}

func (a *api) generate(ctx context.Context, model string, req generateRequest) (*asyncResponse, error) {
	out, _, err := restapi.Exchange[asyncResponse](a.http.R().SetContext(ctx).SetBody(req), http.MethodPost, "/"+httpguard.PathSegment(model), image.ErrInvalidResponse)
	if err != nil {
		return nil, fmt.Errorf("blackforestlabs: request failed: %w", err)
	}
	return out, nil
}

func (a *api) fetchResult(ctx context.Context, pollingURL string) (*pollResult, error) {
	endpoint, err := httpguard.ParseEndpoint(pollingURL)
	if err != nil {
		return nil, fmt.Errorf("blackforestlabs: invalid polling URL: %w", err)
	}
	if !a.polling.Contains(endpoint.Origin()) {
		return nil, fmt.Errorf("%w: blackforestlabs: polling URL: %s", httpguard.ErrOriginNotAllowed, endpoint.Origin())
	}
	client, err := a.credentialedClient(ctx, endpoint.Origin().String())
	if err != nil {
		return nil, err
	}
	out, _, err := restapi.Exchange[pollResult](client.R().SetContext(ctx), http.MethodGet, endpoint.String(), image.ErrInvalidResponse)
	if err != nil {
		return nil, fmt.Errorf("blackforestlabs: poll failed: %w", err)
	}
	return out, nil
}

func (a *api) downloadOutput(ctx context.Context, outputURL string) ([]byte, string, error) {
	body, header, err := restapi.Read(a.download.R().SetContext(ctx), http.MethodGet, outputURL, defaultMaxOutputBytes)
	if err != nil {
		return nil, "", fmt.Errorf("blackforestlabs: download output: %w", err)
	}
	if len(body) == 0 {
		return nil, "", fmt.Errorf("%w: blackforestlabs: download output returned an empty body", image.ErrInvalidResponse)
	}
	return body, header.Get(headerContentType), nil
}
