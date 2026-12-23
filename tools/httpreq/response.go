package httpreq

import (
	"io"
	"net/http"

	"github.com/Tangerg/scope/tools/content"
)

// Response is the answer of a server. Truncated reports that Body was cut at
// the size limit. A Response returned together with an error is incomplete.
type Response struct {
	Status    int                          `json:"status"`
	Headers   map[string][]content.Content `json:"headers,omitempty"`
	Body      content.Content              `json:"body"`
	Truncated bool                         `json:"truncated,omitzero"`
	// Duration is the time it took to send the request and read the body, in
	// the format of [time.Duration.String].
	Duration string `json:"duration"`
}

func newResponseHeaders(header http.Header) map[string][]content.Content {
	headers := make(map[string][]content.Content, len(header))
	for name, values := range header {
		for _, value := range values {
			headers[name] = append(headers[name], content.New([]byte(value)))
		}
	}
	return headers
}

func readCapped(reader io.Reader, maxBytes int64) ([]byte, bool, error) {
	limited := io.LimitReader(reader, maxBytes+1)
	body, err := io.ReadAll(limited)
	if int64(len(body)) > maxBytes {
		return body[:maxBytes], true, err
	}
	return body, false, err
}
