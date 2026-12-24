package restapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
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
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, buildErr := New(t.Context(), httpguard.Config{BaseURL: "https://search.example", HTTPClient: &http.Client{Transport: fixtureTransport(func(r *http.Request) (*http.Response, error) {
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
	client, err := New(t.Context(), httpguard.Config{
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

func TestReadRefusesABodyPastItsLimit(t *testing.T) {
	var body io.Reader
	client, err := New(t.Context(), httpguard.Config{
		BaseURL: "https://files.example",
		HTTPClient: &http.Client{Transport: fixtureTransport(func(request *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"X-Part": {"1"}}, Body: io.NopCloser(body), Request: request, ContentLength: -1}, nil
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	body = strings.NewReader("four")
	content, header, err := Read(client.R().SetContext(t.Context()), http.MethodGet, "/file", 4)
	if err != nil || string(content) != "four" || header.Get("X-Part") != "1" {
		t.Fatalf("a body at its limit returned %q, %v, %v", content, header, err)
	}
	body = blankStream{}
	content, header, err = Read(client.R().SetContext(t.Context()), http.MethodGet, "/file", 4)
	transport, incomplete := errors.AsType[*httpguard.TransportError](err)
	limit, exceeded := errors.AsType[*http.MaxBytesError](err)
	if content != nil || header != nil || !incomplete || transport.Err == nil || !exceeded || limit.Limit != 4 {
		t.Fatalf("a body past its limit returned %d bytes, %v, %v", len(content), header, err)
	}
	body = blankStream{}
	if _, _, err = Exchange[struct{}](client.R().SetContext(t.Context()), http.MethodGet, "/file", errInvalidReply); errors.Is(err, errInvalidReply) {
		t.Fatalf("an oversized answer was judged by its content: %v", err)
	}
	if limit, exceeded = errors.AsType[*http.MaxBytesError](err); !exceeded || limit.Limit != httpguard.DefaultMaxJSONResponseBytes {
		t.Fatalf("Exchange limit error = %v", err)
	}
}

type trackedBody struct {
	io.Reader
	closed int
}

func (t *trackedBody) Close() error {
	t.closed++
	return nil
}

func TestOpenLeavesASuccessUnreadAndReleasesAFailure(t *testing.T) {
	var status int
	var body *trackedBody
	client, err := New(t.Context(), httpguard.Config{
		BaseURL: "https://audio.example",
		HTTPClient: &http.Client{Transport: fixtureTransport(func(request *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Header: make(http.Header), Body: body, Request: request, ContentLength: -1}, nil
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	status, body = http.StatusOK, &trackedBody{Reader: strings.NewReader("audio")}
	response, err := Open(client.R().SetContext(t.Context()), http.MethodPost, "/speech")
	if err != nil || body.closed != 0 {
		t.Fatalf("Open = %v, closed %d", err, body.closed)
	}
	if content, readErr := io.ReadAll(response.Body); readErr != nil || string(content) != "audio" {
		t.Fatalf("stream = %q, %v", content, readErr)
	}
	status, body = http.StatusTooManyRequests, &trackedBody{Reader: strings.NewReader("slow down")}
	response, err = Open(client.R().SetContext(t.Context()), http.MethodPost, "/speech")
	if refused, ok := errors.AsType[*httpguard.ResponseError](err); response != nil || !ok || refused.HTTPStatus() != status || body.closed != 1 {
		t.Fatalf("refused stream = %v, %v, closed %d", response, err, body.closed)
	}
}

func TestOpenStatesWhatBecameOfTheRequest(t *testing.T) {
	refused := errors.New("connection refused")
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/moved" {
			http.Redirect(writer, request, "https://elsewhere.example/speech", http.StatusPermanentRedirect)
			return
		}
		panic(http.ErrAbortHandler)
	}))
	t.Cleanup(server.Close)
	for _, test := range []struct {
		name, path     string
		dial           func(ctx context.Context, network, address string) (net.Conn, error)
		sent, answered bool
		cause          error
	}{
		{name: "no connection", path: "/speech", dial: func(context.Context, string, string) (net.Conn, error) { return nil, refused }, cause: refused},
		{name: "unbuildable URL", path: "/%zz"},
		{name: "no answer", path: "/speech", sent: true},
		{name: "redirect to another origin", path: "/moved", sent: true, answered: true, cause: httpguard.ErrOriginNotAllowed},
	} {
		t.Run(test.name, func(t *testing.T) {
			client, err := New(t.Context(), httpguard.Config{BaseURL: server.URL, HTTPClient: &http.Client{Transport: &http.Transport{DialContext: test.dial}}})
			if err != nil {
				t.Fatal(err)
			}
			response, err := Open(client.R().SetContext(t.Context()), http.MethodPost, test.path)
			stated, ok := err.(interface {
				Sent() bool
				Answered() bool
			})
			if response != nil || !ok || stated.Sent() != test.sent || stated.Answered() != test.answered || test.cause != nil && !errors.Is(err, test.cause) {
				t.Fatalf("Open = %v, %T %v", response, err, err)
			}
		})
	}
}

func TestRequestBodiesReachTheWireAsWritten(t *testing.T) {
	type sent struct {
		body, contentType string
		length            int64
	}
	var got []sent
	client, err := New(t.Context(), httpguard.Config{
		BaseURL: "https://search.example",
		HTTPClient: &http.Client{Transport: fixtureTransport(func(request *http.Request) (*http.Response, error) {
			content, readErr := io.ReadAll(request.Body)
			if readErr != nil {
				return nil, readErr
			}
			got = append(got, sent{string(content), request.Header.Get("Content-Type"), request.ContentLength})
			response := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("{}")), Request: request}
			if request.URL.Path == "/moved" {
				response.StatusCode = http.StatusTemporaryRedirect
				response.Header.Set("Location", "/search")
			}
			return response, nil
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	query := struct {
		Text string `json:"text"`
	}{"a<b"}
	for _, request := range []*resty.Request{
		client.R().SetBody(query),
		client.R().SetHeader("Content-Type", "audio/wav").SetBody([]byte("RIFF")),
	} {
		if _, _, sendErr := Exchange[struct{}](request.SetContext(t.Context()), http.MethodPost, "/moved", errInvalidReply); sendErr != nil {
			t.Fatal(sendErr)
		}
	}
	document, audio := sent{`{"text":"a<b"}`, "application/json", 14}, sent{"RIFF", "audio/wav", 4}
	if want := []sent{document, document, audio, audio}; !slices.Equal(got, want) {
		t.Fatalf("wire requests = %+v, want %+v", got, want)
	}
	_, err = Open(client.R().SetContext(t.Context()).SetBody(map[string]any{"text": func() {}}), http.MethodPost, "/search")
	if _, unsent := errors.AsType[*httpguard.RequestError](err); !unsent || len(got) != 4 {
		t.Fatalf("an unencodable body: %v, %d requests", err, len(got))
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = Open(client.R().SetContext(ended).SetBody(query), http.MethodPost, "/search")
	if _, unsent := errors.AsType[*httpguard.RequestError](err); !unsent || !errors.Is(err, context.Canceled) || len(got) != 4 {
		t.Fatalf("a request of an ended context: %v, %d requests", err, len(got))
	}
}

func TestAFormSendsItsFieldsInOrder(t *testing.T) {
	type field struct{ name, fileName, contentType, data string }
	var got [][]field
	client, err := New(t.Context(), httpguard.Config{
		BaseURL: "https://speech.example",
		HTTPClient: &http.Client{Transport: fixtureTransport(func(request *http.Request) (*http.Response, error) {
			content, readErr := io.ReadAll(request.Body)
			if readErr != nil || request.ContentLength != int64(len(content)) {
				return nil, fmt.Errorf("body of %d bytes announced as %d: %w", len(content), request.ContentLength, readErr)
			}
			request.Body = io.NopCloser(bytes.NewReader(content))
			reader, readErr := request.MultipartReader()
			if readErr != nil {
				return nil, readErr
			}
			var fields []field
			for {
				part, partErr := reader.NextPart()
				if errors.Is(partErr, io.EOF) {
					break
				}
				if partErr != nil {
					return nil, partErr
				}
				data, partErr := io.ReadAll(part)
				if partErr != nil {
					return nil, partErr
				}
				fields = append(fields, field{part.FormName(), part.FileName(), part.Header.Get("Content-Type"), string(data)})
			}
			got = append(got, fields)
			response := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("{}")), Request: request}
			if request.URL.Path == "/moved" {
				response.StatusCode = http.StatusTemporaryRedirect
				response.Header.Set("Location", "/upload")
			}
			return response, nil
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	form := Form{
		{Name: "file", FileName: `a "b".wav`, ContentType: "audio/wav", Data: []byte("RIFF\r\n--")},
		{Name: "options", ContentType: "application/json", Data: []byte(`{"n":1}`)},
	}
	form.Text("term", "first")
	form.Text("term", "")
	if _, _, err := Exchange[struct{}](client.R().SetContext(t.Context()).SetBody(form), http.MethodPost, "/moved", errInvalidReply); err != nil {
		t.Fatal(err)
	}
	want := []field{{"file", `a "b".wav`, "audio/wav", "RIFF\r\n--"}, {"options", "", "application/json", `{"n":1}`}, {"term", "", "", "first"}, {"term", "", "", ""}}
	if len(got) != 2 || !slices.Equal(got[0], want) || !slices.Equal(got[1], want) {
		t.Fatalf("form = %+v, want %+v twice", got, want)
	}
}
