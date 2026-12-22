package elevenlabs

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/Tangerg/scope/core/speech"
	"github.com/Tangerg/scope/httpguard"
)

func TestSpeechStreamClosesErrorResponseWithoutReadingBody(t *testing.T) {
	body := &speechStreamBody{readErr: context.Canceled}
	model, err := NewSpeechModel(t.Context(), SpeechModelConfig{
		APIKey: "test-key", DefaultOptions: speech.Options{Model: "test-model", Voice: "test-voice"},
		HTTPClient: &http.Client{Transport: speechStreamTransport{body: body, status: http.StatusServiceUnavailable}},
	})
	if err != nil {
		t.Fatal(err)
	}
	request, err := speech.NewRequest("hello")
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for response, streamErr := range model.Stream(t.Context(), request) {
		count++
		responseErr, ok := errors.AsType[*httpguard.ResponseError](streamErr)
		if response != nil || !ok || responseErr.HTTPStatus() != http.StatusServiceUnavailable {
			t.Fatalf("response = %v, error = %v", response, streamErr)
		}
	}
	if count != 1 || body.reads != 0 || !body.closed {
		t.Fatalf("events = %d, reads = %d, closed = %t", count, body.reads, body.closed)
	}
}

type speechStreamTransport struct {
	body   *speechStreamBody
	status int
}

func (s speechStreamTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.Body != nil {
		defer request.Body.Close()
	}
	return &http.Response{
		StatusCode: s.status, Header: http.Header{"Content-Type": []string{"audio/mpeg"}},
		Body: s.body, Request: request,
	}, nil
}

type speechStreamBody struct {
	readErr error
	reads   int
	closed  bool
}

func (s *speechStreamBody) Read(buffer []byte) (int, error) {
	s.reads++
	if s.reads > 1 {
		return 0, io.EOF
	}
	return copy(buffer, "audio"), s.readErr
}

func (s *speechStreamBody) Close() error {
	s.closed = true
	return nil
}
