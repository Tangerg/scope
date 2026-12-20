package httpguard_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/Tangerg/scope/httpguard"
)

var errFrameTooLarge = errors.New("frame too large")

// A frame-limited client bounds every response it receives. A request that
// asks for an event stream is bounded per event, so a long stream of small
// events survives while a whole document of the same bytes does not.
func TestFrameLimitClientBoundsEachResponseByItsRequest(t *testing.T) {
	const limit = 32
	// Each event fits the limit; together they exceed it. Every SSE line
	// ending must end an event, including a bare CR.
	stream := "data: first event\n\n" + "data: second event\r\n\r\n" + "data: third event\r\r" + "data: fourth\n\n"
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "text/event-stream")
		switch request.URL.Path {
		case "/failure":
			writer.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(writer, stream)
		case "/oversized":
			_, _ = io.WriteString(writer, "data: "+strings.Repeat("x", limit)+"\n\n")
		default:
			_, _ = io.WriteString(writer, stream)
		}
	}))
	t.Cleanup(server.Close)
	client := httpguard.FrameLimit{MaxBytes: limit, TooLarge: errFrameTooLarge}.Client()
	if http.DefaultClient.Transport != nil {
		t.Fatal("a frame-limited client changed the default client")
	}

	for _, sample := range []struct {
		name     string
		path     string
		events   bool
		tooLarge bool
	}{
		{name: "events", path: "/events", events: true},
		{name: "document", path: "/events", tooLarge: true},
		{name: "failed stream", path: "/failure", events: true, tooLarge: true},
		{name: "oversized event", path: "/oversized", events: true, tooLarge: true},
	} {
		t.Run(sample.name, func(t *testing.T) {
			ctx := t.Context()
			if sample.events {
				ctx = httpguard.WithEventStream(ctx)
			}
			request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+sample.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			response, err := client.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = response.Body.Close() }()
			body, err := io.ReadAll(response.Body)
			if !sample.tooLarge {
				if err != nil || string(body) != stream {
					t.Fatalf("body = %q, %v", body, err)
				}
				return
			}
			if !errors.Is(err, errFrameTooLarge) || len(body) > limit {
				t.Fatalf("read %d bytes, %v", len(body), err)
			}
			// The decoder must not resume a stream past an excess it was refused.
			if _, err := response.Body.Read(make([]byte, 1)); !errors.Is(err, errFrameTooLarge) {
				t.Fatalf("read after refusal = %v", err)
			}
		})
	}
}

func TestFrameLimitRefusesAnUnboundedConfiguration(t *testing.T) {
	for _, limit := range []httpguard.FrameLimit{{TooLarge: errFrameTooLarge}, {MaxBytes: 1}} {
		func() {
			defer func() {
				if recover() == nil {
					t.Fatalf("%+v built a client", limit)
				}
			}()
			limit.Client()
		}()
	}
}

func TestFrameLimitChargesTheLastDelimiterByteBeforeGrantingTheNextEvent(t *testing.T) {
	const prefix = ":\n\n"
	for _, ending := range []string{"\n", "\r", "\r\n"} {
		event := "data: one" + ending + ending
		limit := len(event) - 1
		source := strings.NewReader(prefix + event + event)
		response := &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(iotest.OneByteReader(source)),
		}
		httpguard.FrameLimit{MaxBytes: int64(limit), TooLarge: errFrameTooLarge}.Limit(response, httpguard.BodyEvents)
		data, err := io.ReadAll(response.Body)
		if !errors.Is(err, errFrameTooLarge) || string(data) != prefix+event[:limit] || source.Len() != len(event) {
			t.Errorf("ending %q: data=%q, unread=%d, err=%v", ending, data, source.Len(), err)
		}
	}
}
