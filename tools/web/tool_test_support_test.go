package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/Tangerg/scope/core/tool"
)

func invokeTestTool(ctx context.Context, executable tool.Tool, arguments string) (tool.Output, error) {
	binding, err := tool.Bind(executable)
	if err != nil {
		return tool.Output{}, err
	}
	invocation, err := binding.Contract().Prepare(tool.Request{Name: binding.Contract().Definition().Name, Arguments: arguments}, tool.Admission{})
	if err != nil {
		return tool.Output{}, err
	}
	result, err := binding.Call(ctx, invocation)
	return result.Output, err
}

func settledCause(err error) error {
	if failure, definite := tool.ClassifyFailure(err); definite {
		return failure.Cause()
	}
	return err
}

func TestBackendDiagnosticSentinelsDoNotDetermineToolOutcomes(t *testing.T) {
	for _, test := range []struct {
		sentinel  error
		makeTool  func(error) tool.Tool
		arguments string
	}{
		{ErrInvalidQuery, func(err error) tool.Tool { return mustSearchTool(t, &fakeSearcher{err: err}) }, `{"query":"scope"}`},
		{ErrUnsupportedFilter, func(err error) tool.Tool { return mustSearchTool(t, &fakeSearcher{err: err}) }, `{"query":"scope"}`},
		{ErrUnsupportedFormat, func(err error) tool.Tool { return mustFetchTool(t, &fakeFetcher{err: err}) }, `{"url":"https://example.com"}`},
	} {
		cause := errors.Join(test.sentinel, io.ErrUnexpectedEOF)
		executable := test.makeTool(cause)
		binding, err := tool.Bind(executable)
		if err != nil {
			t.Fatal(err)
		}
		invocation, err := binding.Contract().Prepare(tool.Request{Name: executable.Definition().Name, Arguments: test.arguments}, tool.Admission{})
		if err != nil {
			t.Fatal(err)
		}
		_, err = executable.Call(t.Context(), invocation)
		if _, definite := tool.ClassifyFailure(err); definite || !errors.Is(err, cause) {
			t.Errorf("%v established an outcome: %v", test.sentinel, err)
		}
	}
}

func TestProviderOwnedFailuresPassThrough(t *testing.T) {
	for _, test := range []struct {
		sentinel  error
		makeTool  func(error) tool.Tool
		arguments string
	}{
		{ErrUnsupportedFilter, func(err error) tool.Tool { return mustSearchTool(t, &fakeSearcher{err: err}) }, `{"query":"hello","recency":"hour"}`},
		{ErrInvalidQuery, func(err error) tool.Tool { return mustSearchTool(t, &fakeSearcher{err: err}) }, `{"query":"query"}`},
		{ErrUnsupportedFormat, func(err error) tool.Tool { return mustFetchTool(t, &fakeFetcher{err: err}) }, `{"url":"https://example.com","format":"text"}`},
	} {
		owned, err := tool.NewFailure(tool.FailureConfig{
			Kind: tool.FailureKindFailed, Cause: fmt.Errorf("provider: %w", test.sentinel),
			Output: tool.NewTextOutput("Adjust the request."),
		})
		if err != nil {
			t.Fatal(err)
		}
		_, err = invokeTestTool(t.Context(), test.makeTool(owned), test.arguments)
		if failure, ok := tool.ClassifyFailure(err); !ok || failure != owned {
			t.Errorf("provider-owned %v was replaced: %v", test.sentinel, err)
		}
	}
}
