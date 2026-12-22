package restapi

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/go-resty/resty/v2"

	"github.com/Tangerg/scope/httpguard"
)

type fixtureTransport func(*http.Request) (*http.Response, error)

func (f fixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

var errInvalidReply = errors.New("not a reply")

type blankStream struct{}

func (blankStream) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = ' '
	}
	return len(p), nil
}

func TestNativeFailuresAreBoundedAndCannotEchoSecrets(t *testing.T) {
	const sensitive = "private-credential-in-remote-diagnostic"
	for _, tc := range []struct {
		name    string
		status  int
		body    io.Reader
		want    error
		invalid bool
	}{
		{"null", 200, strings.NewReader("  null "), errEmptyBody, true},
		{"status", 403, strings.NewReader(sensitive), nil, false},
		{"stream", 200, io.LimitReader(blankStream{}, httpguard.DefaultMaxJSONResponseBytes+1), resty.ErrResponseBodyTooLarge, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, buildErr := New(t.Context(), Config{BaseURL: "https://search.example", HTTPClient: &http.Client{Transport: fixtureTransport(func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.status, Header: make(http.Header), Body: io.NopCloser(tc.body), Request: r, ContentLength: -1}, nil
			})}})
			if buildErr != nil {
				t.Fatal(buildErr)
			}
			result, body, err := Exchange[struct{}](c.R().SetContext(t.Context()), http.MethodGet, "/search", errInvalidReply)
			if result != nil || body != nil || err == nil || strings.Contains(err.Error(), sensitive) || tc.want != nil && !errors.Is(err, tc.want) || errors.Is(err, errInvalidReply) != tc.invalid {
				t.Fatalf("native failure returned result=%v, bytes=%d, err=%v", result, len(body), err)
			}
		})
	}
}

func TestExchangePublishesOnlyCompleteJSON(t *testing.T) {
	type reply struct {
		Count int `json:"count"`
	}
	var wire string
	client, err := New(t.Context(), Config{
		BaseURL: "https://search.example",
		HTTPClient: &http.Client{Transport: fixtureTransport(func(request *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/plain"}},
				Body:       io.NopCloser(strings.NewReader(wire)),
				Request:    request,
			}, nil
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	const original = " \n" + `{"count":1,"native":9007199254740993}` + "\r\t"
	wire = original
	value, raw, err := Exchange[reply](client.R().SetContext(t.Context()), http.MethodGet, "/search", errInvalidReply)
	if err != nil || value == nil || value.Count != 1 || string(raw) != original {
		t.Fatalf("received %v, %q, %v", value, raw, err)
	}
	for _, wire = range []string{`{"count":2}{}`, `{"count":2,"count":3}`, "\u00a0{}", "{}\v", "", "\r\t "} {
		next, body, decodeErr := Exchange[reply](client.R().SetContext(t.Context()), http.MethodGet, "/search", errInvalidReply)
		if next != nil || body != nil || !errors.Is(decodeErr, errInvalidReply) {
			t.Errorf("invalid JSON %q returned %v, %q, %v", wire, next, body, decodeErr)
		}
	}
	if value.Count != 1 || string(raw) != original {
		t.Fatal("later requests changed an earlier response")
	}
}

func TestExchangeRejectsASecondResultBeforeDispatch(t *testing.T) {
	client, err := New(t.Context(), Config{
		BaseURL: "https://search.example",
		HTTPClient: &http.Client{Transport: fixtureTransport(func(*http.Request) (*http.Response, error) {
			t.Fatal("sent a request with two response decoders")
			return nil, nil
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	request := client.R().SetContext(t.Context()).SetResult(new(int))
	result, body, err := Exchange[int](request, http.MethodPost, "/search", errInvalidReply)
	if err == nil || body != nil || result != nil {
		t.Fatalf("conflicting result returned %v, %q, %v", result, body, err)
	}
}
