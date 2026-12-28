package typesafe_test

import (
	"context"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdktypesafe "github.com/Tangerg/typesafe-sdk-go"

	"github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/httpguard"
	"github.com/Tangerg/scope/models/typesafe"
)

const mixedReply = `{
	"model":"jev-1.13.0",
	"answers":{
		"urgency":{"type":"score","score":1.4,"confidence":0.8,"legend":{"0":"later","1":"today","2":"now"},"probabilities":{"0":0,"1":0.6,"2":0.4}},
		"billing":{"type":"noul","noul":0},
		"route":{"type":"choice","choice":"support","confidence":0.6,"probabilities":{"billing":0.1,"support":0.9}}
	},
	"usage":{"input_tokens":31,"output_tokens":0}
}`

func newModel(t *testing.T, server *httptest.Server) *typesafe.DecisionModel {
	t.Helper()
	model, err := typesafe.NewDecisionModel(t.Context(), typesafe.DecisionModelConfig{
		APIKey: "test-key", BaseURL: server.URL, HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return model
}

func simpleRequest() decision.Request {
	request, err := decision.NewRequest(jsontext.Value(`"Account question"`), []decision.Question{{
		Name: "billing", Instructions: "Is the ticket about a charge?", Predicate: &decision.PredicateQuestion{},
	}})
	if err != nil {
		panic(err)
	}
	return request
}

func TestDecisionModelConfigValidatesBeforeConstruction(t *testing.T) {
	t.Setenv("TYPESAFE_API_KEY", "environment-key")
	for _, config := range []typesafe.DecisionModelConfig{
		{},
		{APIKey: "explicit", Timeout: -time.Second},
		{APIKey: "explicit", BaseURL: "file:///unavailable"},
		{APIKey: "explicit", DefaultOptions: decision.Options{Model: " invalid "}},
	} {
		if err := config.Validate(); !errors.Is(err, decision.ErrInvalidOptions) {
			t.Fatalf("Validate = %v, want invalid options", err)
		}
		if model, err := typesafe.NewDecisionModel(t.Context(), config); model != nil || !errors.Is(err, decision.ErrInvalidOptions) {
			t.Fatalf("NewDecisionModel = %v, %v; want invalid options", model, err)
		}
	}
}

func TestDecisionUsesTypeSafeSystemOne(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/test/v1/systemone" || r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("unexpected provider request: %s %s", r.Method, r.URL.Path)
		}
		var body struct {
			State     jsontext.Value            `json:"state"`
			Model     string                    `json:"model"`
			Questions map[string]jsontext.Value `json:"questions"`
		}
		if err := jsonv2.UnmarshalRead(r.Body, &body); err != nil {
			t.Errorf("decoding provider request: %v", err)
		}
		if string(body.State) != `{"amount":9007199254740993}` || body.Model != "jev-test" {
			t.Errorf("unexpected input or model %s, %q", body.State, body.Model)
		}
		for name, want := range map[string]string{
			"billing": `{"type":"noul","instructions":"","criteria":{"true":"A disputed charge","false":"A general question"}}`,
			"route":   `{"type":"choice","instructions":"","criteria":{"billing":"Charges","support":null}}`,
			"urgency": `{"type":"score","instructions":"","criteria":["later","today","now"]}`,
		} {
			got := body.Questions[name]
			if err := got.Canonicalize(); err != nil {
				t.Errorf("invalid wire question %s: %v", name, err)
			}
			expected := jsontext.Value(want)
			if err := expected.Canonicalize(); err != nil || string(got) != string(expected) {
				t.Errorf("question %q: %s, want %s", name, got, expected)
			}
		}
		w.Header().Set("X-Typesafe-Request-Id", "request-123")
		_, _ = io.WriteString(w, mixedReply)
	}))
	t.Cleanup(server.Close)
	model, err := typesafe.NewDecisionModel(t.Context(), typesafe.DecisionModelConfig{
		APIKey: "test-key", BaseURL: server.URL + "/test", HTTPClient: server.Client(), DefaultOptions: decision.Options{Model: "jev-default"},
	})
	if err != nil {
		t.Fatal(err)
	}
	request, err := decision.NewRequest(jsontext.Value(`{"amount":9007199254740993}`), []decision.Question{
		{Name: "billing", Predicate: &decision.PredicateQuestion{Yes: "A disputed charge", No: "A general question"}},
		{Name: "urgency", Score: &decision.ScoreQuestion{Levels: []string{"later", "today", "now"}}},
		{Name: "route", Choice: &decision.ChoiceQuestion{Options: map[string]string{"billing": "Charges", "support": ""}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	request.Options.Model = "jev-test"
	response, err := model.Call(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 || response.ValidateFor(request) != nil {
		t.Fatalf("calls=%d response=%+v", calls.Load(), response)
	}
	predicate, score, choice := response.Answers[0].Predicate, response.Answers[1].Score, response.Answers[2].Choice
	if *predicate != 0 || *score.Value != 1.4 || score.Probabilities[2] != 0.4 || choice.Option != "support" || *choice.Confidence != 0.6 || choice.Probabilities["support"] != 0.9 {
		t.Fatalf("unexpected answers: %v %+v %+v", *predicate, score, choice)
	}
	md := response.Metadata
	if md.Model != "jev-1.13.0" || *md.Usage.InputTokens != 31 || *md.Usage.OutputTokens != 0 {
		t.Fatalf("unexpected metadata: %+v", md)
	}
	id, found, err := md.Extra.Decode[string]("typesafe/request_id")
	if id != "request-123" || !found || err != nil {
		t.Fatalf("request id %q, %t, %v", id, found, err)
	}
}

func TestDecisionMalformedResponseKeepsFailureEvidence(t *testing.T) {
	for _, fixture := range []string{
		`{"answers":{"billing":{"type":"noul"}}}`,
		`{"answers":{"billing":{"type":"noul","noul":1.1}}}`,
		`{"answers":{"billing":{"type":"noul","noul":0,"noul":1}}}`,
		`{"answers":{"billing":{"type":"noul","noul":0},"billing":{"type":"noul","noul":1}}}`,
		`{"answers":{"other":{"type":"noul","noul":0}}}`,
		`{"answers":{"billing":{"type":"noul","noul":0},"other":{"type":"noul","noul":0}}}`,
		`{"answers":{"billing":{"type":"choice","choice":"a","confidence":0.8,"probabilities":{"a":null}}}}`,
		`{"answers":{"billing":{"type":"future","noul":0}}}`,
		`{"answers":{"billing":{"type":"noul","noul":0}},"usage":{"input_tokens":-1}}`,
	} {
		t.Run(fixture, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, fixture)
			}))
			t.Cleanup(server.Close)
			response, err := newModel(t, server).Call(t.Context(), simpleRequest())
			if response != nil || !errors.Is(err, decision.ErrInvalidResponse) || invocation.ClassifyFailure(err) != invocation.FailureUnknown {
				t.Fatalf("response=%+v failure=%v", response, err)
			}
		})
	}
}

func TestDecisionRejectionAndSingleHTTPAttempt(t *testing.T) {
	t.Setenv(sdktypesafe.EnvDefaultModel, "ambient-model")
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil || !strings.Contains(string(body), `"model":"jev-latest"`) {
			t.Errorf("SDK default model missing: %s %v", body, err)
		}
		w.Header().Set("Retry-After", "1")
		http.Error(w, "private provider body", http.StatusTooManyRequests)
	}))
	t.Cleanup(server.Close)
	model := newModel(t, server)
	request := simpleRequest()
	request.Options.Model = " bad"
	if _, err := model.Call(t.Context(), request); !errors.Is(err, decision.ErrInvalidOptions) || invocation.ClassifyFailure(err) != invocation.FailureNotExecuted || calls.Load() != 0 {
		t.Fatalf("local rejection: calls=%d error=%v", calls.Load(), err)
	}
	request.Options.Model = ""
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := model.Call(ended, request); !errors.Is(err, context.Canceled) || invocation.ClassifyFailure(err) != invocation.FailureNotExecuted || calls.Load() != 0 {
		t.Fatalf("ended context: calls=%d error=%v", calls.Load(), err)
	}
	_, err := model.Call(t.Context(), request)
	responseError, ok := errors.AsType[*httpguard.ResponseError](err)
	if !ok || responseError.HTTPStatus() != http.StatusTooManyRequests || responseError.HTTPHeader().Get("Retry-After") != "1" || invocation.ClassifyFailure(err) != invocation.FailureFailed || calls.Load() != 1 {
		t.Fatalf("HTTP rejection: calls=%d error=%v", calls.Load(), err)
	}
	if strings.Contains(err.Error(), "private provider body") {
		t.Fatalf("response data leaked into failure: %v", err)
	}
}

type failingTransport struct {
	calls int
	err   error
}

func (f *failingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	f.calls++
	_ = r.Body.Close()
	return nil, f.err
}

func TestDecisionDistinguishesSDKEncodingFromTransportFailure(t *testing.T) {
	transport := new(failingTransport)
	model, err := typesafe.NewDecisionModel(t.Context(), typesafe.DecisionModelConfig{
		APIKey: "test-key", BaseURL: "https://example.invalid", HTTPClient: &http.Client{Transport: transport},
	})
	if err != nil {
		t.Fatal(err)
	}
	// The SDK accepts at most ten levels.
	request, err := decision.NewRequest(jsontext.Value(`"ticket"`), []decision.Question{{
		Name: "severity", Score: &decision.ScoreQuestion{Levels: make([]string, 11)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = model.Call(t.Context(), request)
	if !errors.Is(err, decision.ErrInvalidRequest) || invocation.ClassifyFailure(err) != invocation.FailureNotExecuted || transport.calls != 0 {
		t.Fatalf("SDK admission: calls=%d, error=%v", transport.calls, err)
	}
	transport.err = err
	if _, err := model.Call(t.Context(), simpleRequest()); !errors.Is(err, transport.err) || invocation.ClassifyFailure(err) != invocation.FailureUnknown || transport.calls != 1 {
		t.Fatalf("transport: calls=%d, error=%v", transport.calls, err)
	}
}

func TestDecisionCancellationWhileWaitingForBody(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, `{"answers":`)
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Error(err)
		}
		close(started)
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)
	model := newModel(t, server)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := model.Call(ctx, simpleRequest())
		result <- err
	}()
	select {
	case <-started:
		cancel()
	case <-ctx.Done():
		t.Fatalf("request did not start: %v", ctx.Err())
	}
	if err := <-result; !errors.Is(err, context.Canceled) || invocation.ClassifyFailure(err) != invocation.FailureUnknown {
		t.Fatalf("cancellation: %v", err)
	}
	_, err := model.Call(ctx, simpleRequest())
	if !errors.Is(err, context.Canceled) || invocation.ClassifyFailure(err) != invocation.FailureNotExecuted {
		t.Fatalf("canceled before sending: %v", err)
	}
}

func Example() {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"model":"jev-test","answers":{"billing":{"type":"noul","noul":0.91}}}`)
	}))
	defer server.Close()
	ctx := context.Background()
	model, err := typesafe.NewDecisionModel(ctx, typesafe.DecisionModelConfig{APIKey: "test-key", BaseURL: server.URL})
	if err != nil {
		panic(err)
	}
	request, err := decision.NewRequest(jsontext.Value(`"I was charged twice"`), []decision.Question{{
		Name: "billing", Instructions: "Does the ticket concern billing?", Predicate: &decision.PredicateQuestion{},
	}})
	if err != nil {
		panic(err)
	}
	response, err := model.Call(ctx, request)
	if err != nil {
		panic(err)
	}
	fmt.Printf("billing probability %.2f, usage reported %t\n", *response.First().Predicate, response.Metadata.Usage != nil)
	// Output: billing probability 0.91, usage reported false
}
