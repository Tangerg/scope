package httpguard_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Tangerg/scope/httpguard"
)

func TestAttemptsStateWhatTheWholeCallProves(t *testing.T) {
	cause := errors.New("the call failed")
	const lost = 0
	for _, test := range []struct {
		name           string
		statuses       []int
		sent, answered bool
		status         int
	}{
		{name: "nothing sent"},
		{name: "no response", statuses: []int{lost}, sent: true},
		{name: "refusal", statuses: []int{http.StatusBadRequest}, sent: true, answered: true, status: http.StatusBadRequest},
		{name: "redirect that is not followed", statuses: []int{http.StatusTemporaryRedirect}, sent: true, answered: true, status: http.StatusTemporaryRedirect},
		{name: "broken success", statuses: []int{http.StatusOK}, sent: true},
		{name: "refusal after a refusal", statuses: []int{http.StatusServiceUnavailable, http.StatusBadRequest}, sent: true, answered: true, status: http.StatusBadRequest},
		{name: "refusal after no response", statuses: []int{lost, http.StatusBadRequest}, sent: true, status: http.StatusBadRequest},
		{name: "refusal after a broken success", statuses: []int{http.StatusOK, http.StatusBadRequest}, sent: true, status: http.StatusBadRequest},
		{name: "no response after a refusal", statuses: []int{http.StatusServiceUnavailable, lost}, sent: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var attempts httpguard.Attempts
			for _, status := range test.statuses {
				want := &http.Response{StatusCode: status, Header: http.Header{}}
				response, err := attempts.Apply(newRequest(t.Context(), t, http.NoBody), func(*http.Request) (*http.Response, error) {
					if status == lost {
						return nil, cause
					}
					return want, nil
				})
				if status == lost && (response != nil || !errors.Is(err, cause)) || status != lost && (response != want || err != nil) {
					t.Fatalf("status %d reached the SDK as %v, %v", status, response, err)
				}
			}
			err := attempts.Wrap(cause)
			stated, ok := err.(interface {
				Sent() bool
				Answered() bool
			})
			if !ok || stated.Sent() != test.sent || stated.Answered() != test.answered || !errors.Is(err, cause) {
				t.Fatalf("Wrap() = %T %v", err, err)
			}
			response, found := errors.AsType[*httpguard.ResponseError](err)
			if found != (test.status != 0) || found && response.HTTPStatus() != test.status {
				t.Fatalf("the refusal of the last attempt = %v, want status %d", response, test.status)
			}
			if attempts.Wrap(nil) != nil {
				t.Fatal("a call without an error got one")
			}
		})
	}
}

func TestAFailureInsideASuccessfulResponseIsAnAnswer(t *testing.T) {
	cause := errors.New("overloaded")
	header := http.Header{"Request-Id": {"req_1"}}
	err := httpguard.Attempts{{StatusCode: http.StatusOK, Header: header}}.ResponseError(cause)
	stated, answered := errors.AsType[*httpguard.ResponseError](err)
	if _, uncertain := errors.AsType[*httpguard.TransportError](err); uncertain || !answered || stated.RequestID() != "req_1" || err.Error() != "http response: status 200 (request_id=req_1): overloaded" || !errors.Is(err, cause) {
		t.Fatalf("ResponseError() = %T %v", err, err)
	}
	err = httpguard.Attempts{nil, {StatusCode: http.StatusOK, Header: header}}.ResponseError(cause)
	if _, uncertain := errors.AsType[*httpguard.TransportError](err); !uncertain || !errors.Is(err, cause) {
		t.Fatalf("an answer after a lost attempt = %T %v", err, err)
	}
}

func TestAttemptsSendNoRequestOfAnEndedContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	body := &trackedReader{Reader: strings.NewReader("prompt")}
	var attempts httpguard.Attempts
	response, err := attempts.Apply(newRequest(ctx, t, body), func(*http.Request) (*http.Response, error) {
		t.Error("the request was sent")
		return nil, errors.New("sent")
	})
	if response != nil || !errors.Is(err, context.Canceled) || body.closed != 1 {
		t.Fatalf("Apply() = %v, %v with %d closes", response, err, body.closed)
	}
	if refused, ok := errors.AsType[*httpguard.RequestError](attempts.Wrap(err)); !ok || refused.Sent() || !errors.Is(refused, context.Canceled) {
		t.Fatalf("Wrap() = %v", attempts.Wrap(err))
	}
}

func newRequest(ctx context.Context, t *testing.T, body io.Reader) *http.Request {
	t.Helper()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.example/v1", body)
	if err != nil {
		t.Fatal(err)
	}
	return request
}

type trackedReader struct {
	io.Reader
	closed int
}

func (t *trackedReader) Close() error {
	t.closed++
	return nil
}
