package httpreq

import (
	"context"
	"errors"
	"fmt"

	toolcontract "github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/tools/internal/toolresult"
)

const toolName = "http_request"

func NewTool(client *Client) (toolcontract.Tool, error) {
	if client == nil {
		return nil, ErrNilClient
	}
	typed, err := toolcontract.NewFunc(
		toolcontract.FuncConfig{Name: toolName, Description: description},
		func(ctx context.Context, request Request) (*Response, error) {
			response, err := client.Do(ctx, &request)
			if errors.Is(err, ErrNotSent) {
				return nil, unsentFailure(err)
			}
			if err != nil && response != nil {
				return nil, toolresult.Classify("httpreq: request", response, err)
			}
			return response, err
		},
	)
	if err != nil {
		return nil, fmt.Errorf("httpreq: build tool: %w", err)
	}
	return typed, nil
}

const description = `Execute a single HTTP request and return the response.
- The "url" must be a fully-formed absolute http(s) URL.
- Method defaults to GET. Write methods (POST/PUT/PATCH/DELETE) only work when configured policy allows them.
- Configured policy restricts which hosts, ports and methods are reachable. A policy rejection is final for that host and method; do not retry the same request.
- Response body is capped by the configured policy; when truncated, response.truncated == true.
- Body and header values contain encoding and data: utf8 is readable text; base64 preserves non-UTF8 bytes.
- For body with JSON content, pass a JSON-encoded string as "body" and set Content-Type via "headers".
- Use this for arbitrary REST/JSON APIs. Prefer the dedicated web_search / web_fetch tools for general web pages.`

// The text of a connection error can name internal addresses, which are not for
// the model.
func unsentFailure(cause error) error {
	kind, reason := toolcontract.FailureKindFailed, cause
	switch {
	case errors.Is(cause, ErrAddressNotAllowed):
		kind, reason = toolcontract.FailureKindRejected, ErrAddressNotAllowed
	case errors.Is(cause, ErrNoConnection):
		reason = ErrNoConnection
	case errors.Is(cause, ErrHostNotAllowed), errors.Is(cause, ErrMethodNotAllowed):
		kind = toolcontract.FailureKindRejected
	}
	failure, err := toolcontract.NewFailure(toolcontract.FailureConfig{Kind: kind, Cause: cause, Output: toolcontract.NewTextOutput(reason.Error())})
	if err != nil {
		return errors.Join(cause, err)
	}
	return failure
}
