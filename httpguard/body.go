package httpguard

import (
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

func (m BodyMode) events(response *http.Response) bool {
	switch m {
	case BodyEvents:
		return successful(response)
	case BodyDocumentOrEvents:
		return successfulEventStream(response)
	default:
		return false
	}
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
	if response == nil || response.Body == nil {
		return
	}
	var frames frameAdmission = &documentFrame{remaining: f.MaxBytes}
	if mode.events(response) {
		frames = &eventFrames{limit: f.MaxBytes, remaining: f.MaxBytes}
	}
	response.Body = &boundedBody{body: response.Body, frames: frames, tooLarge: f.TooLarge}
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
	if response != nil {
		mode, _ := request.Context().Value(eventStreamKey{}).(BodyMode)
		f.limit.Limit(response, mode)
	}
	return response, err
}

func successfulEventStream(response *http.Response) bool {
	mediaType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	return successful(response) && err == nil && strings.EqualFold(mediaType, mediaTypeEventStream)
}

func successful(response *http.Response) bool {
	return response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices
}

type frameAdmission interface {
	// available reports the bytes the current frame still admits.
	available() int64
	admit(read []byte) (accepted int, ok bool)
}

type boundedBody struct {
	body     io.ReadCloser
	frames   frameAdmission
	tooLarge error
	failed   bool
}

func (b *boundedBody) Read(destination []byte) (int, error) {
	if b.failed {
		return 0, b.tooLarge
	}
	// One byte past the frame proves the excess; reading further would take
	// bytes from the remote that no decoder can receive.
	if available := b.frames.available(); available < int64(len(destination))-1 {
		destination = destination[:available+1]
	}
	read, readErr := b.body.Read(destination)
	if accepted, ok := b.frames.admit(destination[:read]); !ok {
		b.failed = true
		return accepted, b.tooLarge
	}
	return read, readErr
}

func (b *boundedBody) Close() error {
	return b.body.Close()
}

type documentFrame struct{ remaining int64 }

func (d *documentFrame) available() int64 { return d.remaining }

func (d *documentFrame) admit(read []byte) (int, bool) {
	if int64(len(read)) > d.remaining {
		accepted := int(d.remaining)
		d.remaining = 0
		return accepted, false
	}
	d.remaining -= int64(len(read))
	return len(read), true
}

type eventScan uint8

const (
	lineStart eventScan = iota
	lineData
	dataLineCR
	blankLineCR
)

// eventFrames counts wire bytes up to the empty line that ends an event, so a
// multi-line event cannot bypass a decoder's per-line scanner limit.
type eventFrames struct {
	limit     int64
	remaining int64
	scan      eventScan
}

func (e *eventFrames) available() int64 { return e.remaining }

func (e *eventFrames) admit(read []byte) (int, bool) {
	for index, value := range read {
		if !e.admitByte(value) {
			return index, false
		}
	}
	return len(read), true
}

func (e *eventFrames) admitByte(value byte) bool {
	if e.scan == dataLineCR || e.scan == blankLineCR {
		// A split CRLF charges both bytes to the event the blank line ends.
		eventEnded := e.scan == blankLineCR
		e.scan = lineStart
		if value == '\n' {
			admitted := e.charge()
			if admitted && eventEnded {
				e.remaining = e.limit
			}
			return admitted
		}
		if eventEnded {
			e.remaining = e.limit
		}
	}
	if !e.charge() {
		return false
	}
	switch value {
	case '\r':
		if e.scan == lineData {
			e.scan = dataLineCR
		} else {
			e.scan = blankLineCR
		}
	case '\n':
		if e.scan != lineData {
			e.remaining = e.limit
		}
		e.scan = lineStart
	default:
		e.scan = lineData
	}
	return true
}

func (e *eventFrames) charge() bool {
	e.remaining--
	return e.remaining >= 0
}
