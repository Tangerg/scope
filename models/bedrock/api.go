package bedrock

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/aws/smithy-go"

	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/httpguard"
)

// Credentials are the only identity of a client that has them. It ignores
// credentials and bearer tokens from the environment.
type Credentials struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
}

type apiConfig struct {
	Region      string
	BaseURL     string
	HTTPClient  *http.Client
	Credentials *Credentials
}

func (a apiConfig) validate() error {
	if a.Credentials != nil {
		if a.Credentials.AccessKeyID == "" {
			return errors.New("bedrock: Credentials.AccessKeyID is required")
		}
		if a.Credentials.SecretAccessKey == "" {
			return errors.New("bedrock: Credentials.SecretAccessKey is required")
		}
	}
	return nil
}

type api struct {
	client *bedrockruntime.Client
}

func newAPI(ctx context.Context, config apiConfig) (*api, error) {
	if err := config.validate(); err != nil {
		return nil, err
	}

	var loadOptions []func(*awsconfig.LoadOptions) error
	if config.Region != "" {
		loadOptions = append(loadOptions, awsconfig.WithRegion(config.Region))
	}
	if config.HTTPClient != nil {
		loadOptions = append(loadOptions, awsconfig.WithHTTPClient(config.HTTPClient))
	}
	if config.Credentials != nil {
		loadOptions = append(loadOptions, awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(
			config.Credentials.AccessKeyID,
			config.Credentials.SecretAccessKey,
			config.Credentials.SessionToken,
		)))
	}
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, loadOptions...)
	if err != nil {
		return nil, fmt.Errorf("bedrock: load AWS config: %w", err)
	}

	var bindingErr error
	client := bedrockruntime.NewFromConfig(awsCfg, func(options *bedrockruntime.Options) {
		if config.Credentials != nil {
			// The SDK reads AWS_BEARER_TOKEN_BEDROCK before it calls this
			// function, and prefers it to the credentials.
			options.BearerAuthTokenProvider = nil
			options.AuthSchemePreference = nil
		}
		if config.BaseURL != "" {
			options.BaseEndpoint = aws.String(config.BaseURL)
		}
		httpClient, err := newServiceHTTPClient(ctx, options.HTTPClient, options.BaseEndpoint)
		if err != nil {
			bindingErr = err
			return
		}
		options.HTTPClient = boundedClient{client: httpClient}
	})
	if bindingErr != nil {
		return nil, fmt.Errorf("bedrock: bind HTTP client: %w", bindingErr)
	}
	return &api{client: client}, nil
}

func newServiceHTTPClient(ctx context.Context, nativeClient aws.HTTPClient, endpoint *string) (*http.Client, error) {
	if buildable, ok := nativeClient.(*awshttp.BuildableClient); ok {
		nativeClient = buildable.Freeze()
	}
	httpClient, ok := nativeClient.(*http.Client)
	if !ok {
		return nil, fmt.Errorf("unsupported resolved HTTP client %T", nativeClient)
	}
	if endpoint != nil {
		return httpguard.New(ctx, httpguard.Config{
			HTTPClient: httpClient, BaseURL: *endpoint, RejectRedirects: true,
		})
	}
	owned := *httpClient
	owned.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &owned, nil
}

type boundedClient struct {
	client aws.HTTPClient
}

const converseStreamPathSuffix = "/converse-stream"

func (b boundedClient) Do(request *http.Request) (*http.Response, error) {
	limit := httpguard.ResponseBodyLimit(httpguard.DefaultMaxJSONResponseBytes)
	streaming := strings.HasSuffix(request.URL.Path, converseStreamPathSuffix)
	var response *http.Response
	var err error
	if streaming {
		response, err = limit.ApplyErrors(request, b.client.Do)
	} else {
		response, err = limit.Apply(request, b.client.Do)
	}
	if err == nil && response != nil && response.Body != nil && (!streaming || response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices) {
		response.Body = &boundedResponseBody{source: response.Body, closeBody: sync.OnceValue(response.Body.Close)}
	}
	return response, err
}

// The SDK can report an error of an event stream without closing the body.
type boundedResponseBody struct {
	source    io.ReadCloser
	closeBody func() error
}

func (b *boundedResponseBody) Read(buffer []byte) (int, error) {
	n, err := b.source.Read(buffer)
	if err != nil && !errors.Is(err, io.EOF) {
		err = errors.Join(err, b.Close())
	}
	return n, err
}

func (b *boundedResponseBody) Close() error { return b.closeBody() }

type recordingClient struct {
	client   bedrockruntime.HTTPClient
	attempts *httpguard.Attempts
}

func (r recordingClient) Do(request *http.Request) (*http.Response, error) {
	return r.attempts.Apply(request, r.client.Do)
}

func recordAttempts(attempts *httpguard.Attempts) func(*bedrockruntime.Options) {
	return func(options *bedrockruntime.Options) {
		options.HTTPClient = recordingClient{client: options.HTTPClient, attempts: attempts}
	}
}

func (a *api) converseStream(ctx context.Context, params bedrockruntime.ConverseStreamInput, attempts *httpguard.Attempts) (*bedrockruntime.ConverseStreamEventStream, error) {
	output, err := a.client.ConverseStream(ctx, &params, recordAttempts(attempts))
	if err != nil {
		return nil, attempts.Wrap(err)
	}
	return output.GetStream(), nil
}

// An exception after the end of the answer contradicts it.
func streamFailure(attempts httpguard.Attempts, err error, answered bool) error {
	if _, stated := errors.AsType[smithy.APIError](err); stated && !answered {
		return invocation.FailureOf(attempts.ResponseError(err))
	}
	return invocation.FailureOf(attempts.Wrap(err))
}

func (a *api) invokeEmbedding[T any](ctx context.Context, modelID string, body []byte, result *T) error {
	var attempts httpguard.Attempts
	output, err := a.client.InvokeModel(ctx, &bedrockruntime.InvokeModelInput{
		ModelId:     aws.String(modelID),
		ContentType: aws.String(mediaTypeJSON),
		Accept:      aws.String(mediaTypeJSON),
		Body:        body,
	}, recordAttempts(&attempts))
	if err != nil {
		return attempts.Wrap(err)
	}
	if err := jsonv2.Unmarshal(output.Body, result); err != nil {
		return fmt.Errorf("%w: decode Bedrock embedding response: %w", embedding.ErrInvalidResponse, err)
	}
	return nil
}
