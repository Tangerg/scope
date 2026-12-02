package bedrock

import (
	"context"
	"encoding/json"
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

	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/httpclient"
)

// Credentials binds SigV4 authentication to an explicit identity, such as a
// tenant-scoped integration. Ambient credentials and Bedrock bearer tokens
// cannot replace that identity.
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
			// The service client loads its ambient bearer after the AWS config.
			// Explicit credentials own this binding's identity, so retain the
			// default SigV4 ordering without an ambient bearer alternative.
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
		options.HTTPClient = requestBodyClient{client: httpClient}
	})
	if bindingErr != nil {
		return nil, fmt.Errorf("bedrock: bind HTTP client: %w", bindingErr)
	}
	return &api{client: client}, nil
}

func newServiceHTTPClient(ctx context.Context, nativeClient aws.HTTPClient, endpoint *string) (*http.Client, error) {
	if buildable, ok := nativeClient.(*awshttp.BuildableClient); ok {
		// Freeze after SDK initialization retains its resolved transport timeouts.
		nativeClient = buildable.Freeze()
	}
	httpClient, ok := nativeClient.(*http.Client)
	if !ok {
		return nil, fmt.Errorf("unsupported resolved HTTP client %T", nativeClient)
	}
	if endpoint != nil {
		return httpclient.New(ctx, httpclient.Config{
			HTTPClient: httpClient, BaseURL: *endpoint, RejectRedirects: true,
		})
	}
	// The SDK owns regional endpoint resolution, including FIPS aliases.
	// Redirects cannot replace that destination or change the signed operation.
	owned := *httpClient
	owned.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &owned, nil
}

type requestBodyClient struct {
	client aws.HTTPClient
}

const converseStreamPathSuffix = "/converse-stream"

func (r requestBodyClient) Do(request *http.Request) (*http.Response, error) {
	// Smithy's closed WriterTo returns EOF where io.Copy expects nil. The
	// transport can finish copying after response headers arrive, so expose
	// only Read/Close to keep that EOF from closing the live response connection.
	if request.Body != nil && request.Body != http.NoBody {
		clone := request.Clone(request.Context())
		clone.Body = struct{ io.ReadCloser }{request.Body}
		request = clone
	}
	limit := httpclient.ResponseBodyLimit(httpclient.DefaultMaxJSONResponseBytes)
	streaming := strings.HasSuffix(request.URL.Path, converseStreamPathSuffix)
	var response *http.Response
	var err error
	if streaming {
		response, err = limit.ApplyErrors(request, r.client.Do)
	} else {
		response, err = limit.Apply(request, r.client.Do)
	}
	if err == nil && response != nil && response.Body != nil && (!streaming || response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices) {
		response.Body = &boundedResponseBody{source: response.Body, closeBody: sync.OnceValue(response.Body.Close)}
	}
	return response, err
}

// The SDK's event-stream error path can return without closing an unread body.
// A failed bounded read must release it before handing that error to the SDK.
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

// converseStream returns the event stream rather than the output envelope,
// because that is all a caller does with the output: the envelope carries the
// stream and nothing else a caller reads. It also keeps the surface one the SDK
// can be tested against — an output's stream field is unexported with no
// setter, while an event stream exposes its Reader for exactly that purpose.
func (a *api) converseStream(ctx context.Context, params bedrockruntime.ConverseStreamInput) (*bedrockruntime.ConverseStreamEventStream, error) {
	output, err := a.client.ConverseStream(ctx, &params)
	if err != nil {
		return nil, err
	}
	return output.GetStream(), nil
}

func (a *api) invokeEmbedding[T any](ctx context.Context, modelID string, body []byte, result *T) (json.RawMessage, error) {
	output, err := a.client.InvokeModel(ctx, &bedrockruntime.InvokeModelInput{
		ModelId:     aws.String(modelID),
		ContentType: aws.String(mediaTypeJSON),
		Accept:      aws.String(mediaTypeJSON),
		Body:        body,
	})
	if err != nil {
		return nil, err
	}
	if err := jsonv2.Unmarshal(output.Body, result); err != nil {
		return nil, fmt.Errorf("%w: decode Bedrock embedding response: %w", embedding.ErrInvalidResponse, err)
	}
	return output.Body, nil
}
