package httpguard

import (
	"bytes"
	"context"
	"io"
	"mime"
	"net/http"
	"strings"
)

const mediaTypeEventStream = "text/event-stream"

// BodyMode chooses how a FrameLimit admits one response body.
type BodyMode uint8

const (
	// BodyDocument bounds the whole body as one frame.
	BodyDocument BodyMode = iota
	// BodyDocumentOrEvents bounds each event of a successful
	// text/event-stream response and the whole body of any other response.
	BodyDocumentOrEvents
	// BodyEvents bounds each event of every successful response and the whole
	// body of any other response. It serves a streaming request whose decoder
	// reads any success as events, whatever media type the server declares.
	BodyEvents
)

func (b BodyMode) frame(response *http.Response) frameState {
	if !successful(response) {
		return documentFrame
	}
	switch b {
	case BodyEvents:
		return lineStart
	case BodyDocumentOrEvents:
		mediaType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
		if err == nil && strings.EqualFold(mediaType, mediaTypeEventStream) {
			return lineStart
		}
	}
	return documentFrame
}

// FrameLimit bounds the bytes a reader admits per frame: a whole document, or
// one server-sent event including comments, BOM, and delimiters. Empty lines
// reset admission, so long-lived streams keep backpressure without a total
// ceiling. The limit preserves bytes; the decoder still interprets them.
// TooLarge is the error a reader receives once a frame exceeds MaxBytes.
type FrameLimit struct {
	MaxBytes int64
	TooLarge error
}

func (f FrameLimit) validate() {
	if f.MaxBytes <= 0 || f.TooLarge == nil {
		panic("httpguard: a frame limit needs a positive size and a size error")
	}
}

// Limit replaces the response body with one that admits bytes as they are
// read, before a decoder can allocate for an untrusted response.
func (f FrameLimit) Limit(response *http.Response, mode BodyMode) {
	f.validate()
	f.wrap(response, mode)
}

func (f FrameLimit) wrap(response *http.Response, mode BodyMode) {
	if response != nil && response.Body != nil {
		response.Body = f.bound(response.Body, mode.frame(response))
	}
}

func (f FrameLimit) bound(body io.ReadCloser, state frameState) *boundedBody {
	return &boundedBody{body: body, limit: f, remaining: f.MaxBytes, state: state}
}

type eventStreamKey struct{}

// WithEventStream lets a Client built by FrameLimit admit a successful
// text/event-stream response per event instead of as one document.
func WithEventStream(ctx context.Context) context.Context {
	return context.WithValue(ctx, eventStreamKey{}, BodyDocumentOrEvents)
}

// Client returns a copy of http.DefaultClient whose transport limits every
// response. A request context from WithEventStream selects event admission.
func (f FrameLimit) Client() *http.Client {
	f.validate()
	client := *http.DefaultClient
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	client.Transport = frameLimitTransport{base: base, limit: f}
	return &client
}

type frameLimitTransport struct {
	base  http.RoundTripper
	limit FrameLimit
}

func (f frameLimitTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := f.base.RoundTrip(request)
	mode, _ := request.Context().Value(eventStreamKey{}).(BodyMode)
	f.limit.wrap(response, mode)
	return response, err
}

func successful(response *http.Response) bool {
	return response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices
}

type frameState uint8

const (
	documentFrame frameState = iota
	lineStart
	lineData
	dataLineCR
	blankLineCR
)

type boundedBody struct {
	body      io.ReadCloser
	limit     FrameLimit
	remaining int64
	state     frameState
}

func (b *boundedBody) Read(destination []byte) (int, error) {
	if b.remaining < 0 {
		return 0, b.limit.TooLarge
	}
	// Read only the one byte that proves an excess. A new frame can
	// only increase the allowance, so only the last byte can overflow.
	if b.remaining < int64(len(destination))-1 {
		destination = destination[:b.remaining+1]
	}
	n, err := b.body.Read(destination)
	if b.state == documentFrame {
		b.remaining -= int64(n)
	} else {
		b.admitEvents(destination[:n])
	}
	if b.remaining < 0 {
		return n - 1, b.limit.TooLarge
	}
	return n, err
}

func (b *boundedBody) Close() error {
	return b.body.Close()
}

func (b *boundedBody) admitEvents(data []byte) {
	nextCR := 0
	for at := 0; at < len(data); {
		if b.state == dataLineCR || b.state == blankLineCR {
			// Charge both bytes of CRLF to the same event, even on split reads.
			if data[at] == '\n' {
				b.remaining--
				at++
			}
			b.endLine()
			continue
		}

		first := data[at]
		at++
		b.remaining--
		switch first {
		case '\r':
			if b.state == lineStart {
				b.state = blankLineCR
			} else {
				b.state = dataLineCR
			}
		case '\n':
			b.endLine()
		default:
			b.state = lineData
			if at == len(data) {
				return
			}
			// Bound each LF search by the next CR. Both searches advance
			// monotonically even when a stream uses only one delimiter.
			if at > nextCR {
				nextCR = indexOrEnd(data, at, '\r')
			}
			end := indexOrEnd(data[:nextCR], at, '\n')
			b.remaining -= int64(end - at)
			at = end
		}
	}
}

func indexOrEnd(data []byte, start int, value byte) int {
	if index := bytes.IndexByte(data[start:], value); index >= 0 {
		return start + index
	}
	return len(data)
}

func (b *boundedBody) endLine() {
	// A delimiter that crossed the limit cannot start a new frame.
	if b.remaining >= 0 && (b.state == lineStart || b.state == blankLineCR) {
		b.remaining = b.limit.MaxBytes
	}
	b.state = lineStart
}
