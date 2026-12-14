package web

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"testing"

	toolcontract "github.com/Tangerg/scope/core/tool"
)

type fakeFetcher struct {
	last    *FetchRequest
	content string
	err     error
}

func (f *fakeFetcher) Fetch(_ context.Context, req *FetchRequest) (string, error) {
	f.last = req
	if f.err != nil {
		return "", f.err
	}
	return f.content, nil
}

func TestFetchNewTool_NilFetcher(t *testing.T) {
	for _, fetcher := range []Fetcher{nil, (*fakeFetcher)(nil)} {
		if _, err := NewFetchTool(fetcher); !errors.Is(err, ErrMissingFetcher) {
			t.Fatalf("NewFetchTool(%#v) error = %v, want ErrMissingFetcher", fetcher, err)
		}
	}
}

func TestFetchTool_Call_EmptyURL(t *testing.T) {
	fetcher := &fakeFetcher{}
	tool := mustFetchTool(t, fetcher)
	if _, err := invokeTestTool(t.Context(), tool, `{"url":""}`); err == nil {
		t.Fatal("Call empty url: want schema admission error")
	}
	_, err := invokeTestTool(t.Context(), tool, `{"url":"   "}`)
	rejection, public := toolcontract.ClassifyInputRejection(err)
	if !public || !errors.Is(err, toolcontract.ErrInvalidInvocation) || !errors.Is(rejection.Cause(), ErrEmptyURL) {
		t.Fatalf("Call blank url: err = %v, want admission rejection wrapping ErrEmptyURL", err)
	}
	if fetcher.last != nil {
		t.Error("blank url reached the fetcher")
	}
}

func TestFetchTool_Call_EnforcesAdvertisedContract(t *testing.T) {
	fetcher := &fakeFetcher{}
	tool := mustFetchTool(t, fetcher)
	for _, arguments := range []string{
		`{"url":"https://example.com","response_format":"text"}`,
		`{"url":"https://example.com","format":"json"}`,
		`{"url":"relative/path"}`,
		`{"url":"http://:80/page"}`,
		`{bad json`,
	} {
		fetcher.last = nil
		if _, err := invokeTestTool(t.Context(), tool, arguments); err == nil {
			t.Errorf("Call(%s): want contract error", arguments)
		}
		if fetcher.last != nil {
			t.Errorf("Call(%s): invalid arguments reached fetcher", arguments)
		}
	}
}

func TestFetchToolRejectsInvalidProviderContent(t *testing.T) {
	tool, err := NewFetchTool(&fakeFetcher{content: "\xff"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := invokeTestTool(t.Context(), tool, `{"url":"https://example.com"}`); !errors.Is(settledCause(err), ErrInvalidFetchResponse) {
		t.Fatalf("invalid UTF-8 content was accepted: %v", err)
	}
}

func TestFetchToolAnswersInTheRequestedFormat(t *testing.T) {
	for _, format := range []ContentFormat{FormatMarkdown, FormatHTML, FormatText} {
		fetcher := &fakeFetcher{content: "body"}
		output, err := invokeTestTool(t.Context(), mustFetchTool(t, fetcher), `{"url":"https://example.com","format":"`+string(format)+`"}`)
		if err != nil {
			t.Fatal(err)
		}
		if fetcher.last == nil || fetcher.last.URL != "https://example.com" || fetcher.last.Format != format {
			t.Fatalf("fetcher received %+v, want the requested URL and format %q", fetcher.last, format)
		}
		var response FetchResponse
		if err := jsonv2.Unmarshal(output.Details, &response); err != nil || response.Format != format || response.Content != "body" {
			t.Fatalf("response=%+v error=%v, want format %q", response, err, format)
		}
	}
}

func TestFetchContentFormat(t *testing.T) {
	if got, err := ContentFormat("").Normalize(); err != nil || got != FormatMarkdown {
		t.Fatalf("empty ContentFormat.Normalize() = %q, %v; want %q", got, err, FormatMarkdown)
	}
	if got, err := ContentFormat("json").Normalize(); got != "" || !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("ContentFormat(json).Normalize() = %q, %v", got, err)
	}
	if err := FormatText.Validate(); err != nil {
		t.Fatalf("FormatText.Validate() error = %v", err)
	}
	if err := ContentFormat("json").Validate(); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("ContentFormat(json).Validate() error = %v, want ErrInvalidFormat", err)
	}
}

func TestFetchRequestPrepareReturnsNormalizedCopy(t *testing.T) {
	original := &FetchRequest{URL: "  https://example.com/page  "}
	if err := original.Validate(); err != nil {
		t.Fatal(err)
	}
	prepared, err := original.Prepare()
	if err != nil {
		t.Fatal(err)
	}
	if prepared.URL != "https://example.com/page" || prepared.Format != FormatMarkdown {
		t.Fatalf("prepared request = %#v", prepared)
	}
	if original.URL != "  https://example.com/page  " || original.Format != "" {
		t.Fatalf("Prepare mutated its input: %#v", original)
	}
}

func mustFetchTool(t *testing.T, port Fetcher) toolcontract.Tool {
	t.Helper()
	tool, err := NewFetchTool(port)
	if err != nil {
		t.Fatal(err)
	}
	return tool
}

func TestFetchRequestValidateAndPrepareAgree(t *testing.T) {
	for _, request := range []*FetchRequest{
		{URL: " ", Format: "pdf"},
		{URL: "ftp://example.com", Format: "pdf"},
		{URL: "https://example.com", Format: "pdf"},
	} {
		_, prepareErr := request.Prepare()
		rejection, public := toolcontract.ClassifyInputRejection(request.Validate())
		if prepareErr == nil || !public || !errors.Is(rejection.Cause(), prepareErr) {
			t.Fatalf("%+v: Prepare = %v, Validate = %v", request, prepareErr, rejection)
		}
	}
}
