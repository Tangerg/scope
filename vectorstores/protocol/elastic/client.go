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

var ErrResponseLimit = errors.New("elastic: native response exceeds MaxResponseBytes")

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
	return c.readUpTo(ctx, call, c.maxResponseBytes)
}

// readPage reads one page of a scan. It receives no more than one byte past the
// remaining grant and charges what arrived, so that byte exhausts the meter.
func (c *client) readPage(meter *vectorstore.ScanMeter, call call) ([]byte, error) {
	granted := meter.RemainingBytes()
	if granted <= 0 {
		return nil, vectorstore.ErrScanBudget
	}
	raw, err := c.readUpTo(meter.Context(), call, min(granted, c.maxResponseBytes))
	return raw, errors.Join(err, meter.ChargePage(0, int64(len(raw))))
}

func (c *client) readUpTo(ctx context.Context, call call, limit int64) (raw []byte, err error) {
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
	raw, err = io.ReadAll(io.LimitReader(response.Body, limit+1))
	err = errors.Join(callErr, err)
	// A failed exchange without a status has no HTTP envelope to classify.
	if response.StatusCode == 0 && callErr != nil {
		return nil, err
	}
	if int64(len(raw)) > c.maxResponseBytes {
		err = errors.Join(err, ErrResponseLimit)
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		err = errors.Join(err, httpguard.NewResponseError(response.StatusCode, response.Header))
	}
	return raw, err
}
