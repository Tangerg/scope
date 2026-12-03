package modeltest

import (
	"fmt"
	"net/http"
	"net/http/httptest"
)

// SSEEvent is one server-sent event. An empty Event writes a data-only event.
type SSEEvent struct {
	Event string
	Data  string
}

// SSEServer emits the supplied events in order. The caller supplies the
// complete sequence, including any provider terminator, and owns server cleanup.
func SSEServer(events []SSEEvent) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "stream unsupported", http.StatusInternalServerError)
			return
		}
		for _, e := range events {
			if e.Event != "" {
				fmt.Fprintf(w, "event: %s\n", e.Event)
			}
			fmt.Fprintf(w, "data: %s\n\n", e.Data)
			flusher.Flush()
		}
	}))
}
