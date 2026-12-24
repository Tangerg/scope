package httpreq

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/httpguard"
	"github.com/Tangerg/scope/tools/content"
)

// Client sends requests within the limits of a [ClientConfig]. A redirect must
// stay within them too; one to another origin drops the headers of the request,
// and fails if the request has a body. A Client is safe for concurrent use.
type Client struct {
	transport *http.Client
	headers   http.Header
	policy    clientPolicy
}

func NewClient(config ClientConfig) (*Client, error) {
	policy, err := config.compilePolicy()
	if err != nil {
		return nil, err
	}

	transport := new(http.Client)
	if config.HTTPClient != nil {
		*transport = *config.HTTPClient
	}
	if lo.IsNil(transport.Transport) {
		transport.Transport = policy.addresses.directTransport()
	}
	hostRedirect := transport.CheckRedirect
	transport.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := policy.checkRedirect(req, via); err != nil {
			return err
		}
		if hostRedirect != nil {
			if err := hostRedirect(req, via); err != nil {
				return err
			}
			if err := policy.checkRedirect(req, via); err != nil {
				return err
			}
		}
		if len(via) == 0 {
			return nil
		}
		origin, err := httpguard.NewOrigin(via[0].URL)
		if err != nil {
			return err
		}
		destination, err := httpguard.NewOrigin(req.URL)
		if err != nil {
			return err
		}
		if origin != destination {
			if req.Body != nil && req.Body != http.NoBody {
				return ErrRedirectBody
			}
			clear(req.Header)
			req.Host = req.URL.Host
		}
		return nil
	}
	headers := make(http.Header, len(config.DefaultHeaders))
	for name, value := range config.DefaultHeaders {
		headers.Set(name, value)
	}
	return &Client{transport: transport, headers: headers, policy: policy}, nil
}

// Do sends request. After an error the server may still have acted on the
// request, unless the error is an [ErrNotSent]. If reading the body fails, Do
// returns what it received together with the error.
func (c *Client) Do(ctx context.Context, request *Request) (*Response, error) {
	if c == nil {
		return nil, ErrNilClient
	}
	method, target, err := c.admit(request)
	if err != nil {
		return nil, &unsentError{err}
	}
	callContext, cancel := context.WithTimeout(ctx, request.timeout(c.policy.defaultTimeout))
	defer cancel()
	callContext, sent := httpguard.WithSendTrace(callContext)

	var payload io.Reader
	if request.Body != "" {
		payload = strings.NewReader(request.Body)
	}
	wire, err := http.NewRequestWithContext(callContext, string(method), target.String(), payload)
	if err != nil {
		return nil, &unsentError{err}
	}
	wire.Header = c.headers.Clone()
	for name, value := range request.Headers {
		wire.Header.Set(name, value)
	}
	if authority := wire.Header.Get(authorityHeader); authority != "" {
		wire.Host = authority
		wire.Header.Del(authorityHeader)
	}
	startedAt := time.Now()
	response, err := c.transport.Do(wire)
	if err != nil && !sent() && ctx.Err() == nil {
		return nil, &unsentError{fmt.Errorf("%w %q: %w", ErrNoConnection, target.Hostname(), err)}
	}
	if err != nil {
		return nil, fmt.Errorf("httpreq: execute %s request to host %q: %w", method, target.Hostname(), err)
	}
	bodyReader := response.Body
	body, truncated, err := readCapped(bodyReader, c.policy.maxResponseBytes)
	err = errors.Join(err, bodyReader.Close())
	result := &Response{
		Status:    response.StatusCode,
		Headers:   newResponseHeaders(response.Header),
		Body:      content.New(body),
		Truncated: truncated,
		Duration:  time.Since(startedAt).String(),
	}
	if err != nil {
		return result, fmt.Errorf("httpreq: consume response body from host %q: %w", target.Hostname(), err)
	}
	return result, nil
}

type unsentError struct{ err error }

func (u *unsentError) Error() string   { return u.err.Error() }
func (u *unsentError) Unwrap() []error { return []error{ErrNotSent, u.err} }

func (c *Client) admit(request *Request) (Method, *url.URL, error) {
	method, target, err := request.admit()
	if err != nil {
		return "", nil, err
	}
	if !c.policy.allowsMethod(method) {
		return "", nil, fmt.Errorf("%w: %s", ErrMethodNotAllowed, method)
	}
	if !c.policy.allowedHosts.Allows(target) {
		return "", nil, fmt.Errorf("%w: %s", ErrHostNotAllowed, target.Host)
	}
	return method, target, nil
}
