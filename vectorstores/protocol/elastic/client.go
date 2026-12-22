package elastic

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"

	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/httpguard"
)

const (
	DefaultMaxResponseBytes int64 = 16 << 20
	mediaTypeJSON                 = "application/json"
	mediaTypeNDJSON               = "application/x-ndjson"
)

// client owns bounded response consumption and closure. perform borrows the
// host's native streaming transport without changing its retry or auth policy.
type client struct {
	perform          func(*http.Request) (*http.Response, error)
	maxResponseBytes int64
}

// call is one native request. Its path is already escaped, so an encoded
// segment keeps its encoding.
type call struct {
	method      string
	path        string
	query       url.Values
	contentType string
	body        []byte
}

// read retains received bytes with their errors, because acknowledgments and
// scroll cleanup cursors can remain meaningful after a read or Close failure.
func (c *client) read(ctx context.Context, call call) ([]byte, error) {
	return c.exchange(ctx, call, nil)
}

// readPage reads one page of a scan and charges its bytes to the meter. A host
// transport may report an elapsed grant as a bare deadline, so its cause is added.
func (c *client) readPage(meter *vectorstore.ScanMeter, call call) ([]byte, error) {
	raw, err := c.exchange(meter.Context(), call, meter)
	return raw, errors.Join(err, context.Cause(meter.Context()))
}

func (c *client) exchange(ctx context.Context, call call, meter *vectorstore.ScanMeter) (raw []byte, err error) {
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	endpoint, err := url.Parse(call.path)
	if err != nil {
		return nil, err
	}
	endpoint.RawQuery = call.query.Encode()
	request, err := http.NewRequestWithContext(ctx, call.method, endpoint.String(), bytes.NewReader(call.body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", mediaTypeJSON)
	request.Header.Set("Content-Type", call.contentType)
	response, callErr := c.perform(request)
	if response == nil {
		return nil, callErr
	}
	defer func() { err = errors.Join(err, response.Body.Close()) }()
	page := io.Reader(http.MaxBytesReader(nil, response.Body, c.maxResponseBytes))
	if meter != nil {
		page = meter.Reader(page)
	}
	raw, err = io.ReadAll(page)
	err = errors.Join(callErr, err)
	// A failed exchange without a status has no HTTP envelope to classify.
	if response.StatusCode == 0 && callErr != nil {
		return nil, err
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		err = errors.Join(err, httpguard.NewResponseError(response.StatusCode, response.Header))
	}
	return raw, err
}
