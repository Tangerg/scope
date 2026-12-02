package httpclient_test

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/Tangerg/scope/core/httpclient"
)

func TestResponseBudgetBoundsEveryResponseTogether(t *testing.T) {
	if _, err := httpclient.NewResponseBudget(0); err == nil {
		t.Fatal("an empty budget was granted")
	}
	budget, err := httpclient.NewResponseBudget(12)
	if err != nil {
		t.Fatal(err)
	}
	page := func(body string, status int) func(*http.Request) (*http.Response, error) {
		return func(request *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Request: request}, nil
		}
	}
	response, err := budget.Apply(&http.Request{}, page(`{"page":1}`, http.StatusOK))
	if err != nil {
		t.Fatal(err)
	}
	if content, _ := io.ReadAll(response.Body); string(content) != `{"page":1}` {
		t.Fatalf("body = %q", content)
	}
	if _, overErr := budget.Apply(&http.Request{}, page(`{"p":2}`, http.StatusOK)); overErr == nil {
		t.Fatal("a second page exceeded the shared budget")
	}
	fresh, err := httpclient.NewResponseBudget(64)
	if err != nil {
		t.Fatal(err)
	}
	if _, truncatedErr := fresh.Apply(&http.Request{}, page(`{`, http.StatusOK)); truncatedErr == nil {
		t.Fatal("a truncated successful body was admitted")
	}
	if envelope, envelopeErr := fresh.Apply(&http.Request{}, page(`not json`, http.StatusBadGateway)); envelopeErr != nil || envelope.StatusCode != http.StatusBadGateway {
		t.Fatalf("an error envelope lost its status: %v", envelopeErr)
	}
}

func TestResponseBudgetChargesBytesBeforeReadOrCloseFailure(t *testing.T) {
	failure := errors.New("interrupted response")
	for _, test := range []struct {
		name string
		body trackedBody
	}{
		{"read", trackedBody{Reader: io.MultiReader(strings.NewReader("123456"), iotest.ErrReader(failure))}},
		{"close", trackedBody{Reader: strings.NewReader("123456"), closeError: failure}},
	} {
		t.Run(test.name, func(t *testing.T) {
			budget, err := httpclient.NewResponseBudget(10)
			if err != nil {
				t.Fatal(err)
			}
			if response, applyErr := budget.Apply(&http.Request{}, func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: &test.body}, nil
			}); response != nil || !errors.Is(applyErr, failure) || test.body.closed != 1 {
				t.Fatalf("failed body = %v, %v, closes = %d", response, applyErr, test.body.closed)
			}

			response, err := budget.Apply(&http.Request{}, func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("12345"))}, nil
			})
			limit, ok := errors.AsType[*http.MaxBytesError](err)
			if response != nil || !ok || limit.Limit != 4 {
				t.Fatalf("next response = %v, %v, want a four-byte limit", response, err)
			}
		})
	}
}

func TestExhaustedResponseBudgetStopsBeforeNextRequest(t *testing.T) {
	budget, err := httpclient.NewResponseBudget(4)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	next := func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("null"))}, nil
	}
	if _, err = budget.Apply(&http.Request{}, next); err != nil {
		t.Fatal(err)
	}
	response, err := budget.Apply(&http.Request{}, next)
	if _, limited := errors.AsType[*http.MaxBytesError](err); response != nil || !limited || calls != 1 {
		t.Fatalf("exhausted grant = %v, %v, transport was called %d times", response, err, calls)
	}
}
