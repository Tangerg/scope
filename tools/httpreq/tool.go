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
			if admission, ok := errors.AsType[*admissionError](err); ok {
				return nil, admissionFailure(admission)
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

// admissionFailure is the definite outcome of a request the client never sent:
// a policy refusal is a rejection and an invalid request a failure.
func admissionFailure(admission *admissionError) error {
	kind := toolcontract.FailureKindFailed
	if errors.Is(admission, ErrHostNotAllowed) || errors.Is(admission, ErrMethodNotAllowed) {
		kind = toolcontract.FailureKindRejected
	}
	return toolcontract.FailureFromCause(kind, fmt.Errorf("httpreq: request: %w", admission))
}
