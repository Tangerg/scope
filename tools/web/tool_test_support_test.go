package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"testing"

	toolcontract "github.com/Tangerg/scope/core/tool"
)

func invokeTestTool(ctx context.Context, executable toolcontract.Tool, arguments string) (toolcontract.Output, error) {
	binding, err := toolcontract.Bind(executable)
	if err != nil {
		return toolcontract.Output{}, err
	}
	invocation, err := binding.Contract().Prepare(toolcontract.Request{Name: binding.Contract().Definition().Name, Arguments: arguments}, toolcontract.Admission{})
	if err != nil {
		return toolcontract.Output{}, err
	}
	result, err := binding.Call(ctx, invocation)
	return result.Output, err
}

// settledCause reads the diagnostic behind a Binding-settled definite failure.
func settledCause(err error) error {
	if failure, definite := toolcontract.ClassifyFailure(err); definite {
		return failure.Cause()
	}
	return err
}

func TestBackendDiagnosticSentinelsDoNotDetermineToolOutcomes(t *testing.T) {
	for _, test := range []struct {
		sentinel  error
		makeTool  func(error) toolcontract.Tool
		arguments string
	}{
		{ErrInvalidQuery, func(err error) toolcontract.Tool { return mustSearchTool(t, &fakeSearcher{err: err}) }, `{"query":"scope"}`},
		{ErrUnsupportedFilter, func(err error) toolcontract.Tool { return mustSearchTool(t, &fakeSearcher{err: err}) }, `{"query":"scope"}`},
		{ErrUnsupportedFormat, func(err error) toolcontract.Tool { return mustFetchTool(t, &fakeFetcher{err: err}) }, `{"url":"https://example.com"}`},
	} {
		cause := errors.Join(test.sentinel, io.ErrUnexpectedEOF)
		executable := test.makeTool(cause)
		binding, err := toolcontract.Bind(executable)
		if err != nil {
			t.Fatal(err)
		}
		invocation, err := binding.Contract().Prepare(toolcontract.Request{Name: executable.Definition().Name, Arguments: test.arguments}, toolcontract.Admission{})
		if err != nil {
			t.Fatal(err)
		}
		// A Binding settles safe calls separately from the outcome supplied by the tool.
		_, err = executable.Call(t.Context(), invocation)
		if _, definite := toolcontract.ClassifyFailure(err); definite || !errors.Is(err, cause) {
			t.Errorf("%v established an outcome: %v", test.sentinel, err)
		}
	}
}

// A definite failure the provider owns is the tool's outcome, unchanged.
func TestProviderOwnedFailuresPassThrough(t *testing.T) {
	for _, test := range []struct {
		sentinel  error
		makeTool  func(error) toolcontract.Tool
		arguments string
	}{
		{ErrUnsupportedFilter, func(err error) toolcontract.Tool { return mustSearchTool(t, &fakeSearcher{err: err}) }, `{"query":"hello","recency":"hour"}`},
		{ErrInvalidQuery, func(err error) toolcontract.Tool { return mustSearchTool(t, &fakeSearcher{err: err}) }, `{"query":"query"}`},
		{ErrUnsupportedFormat, func(err error) toolcontract.Tool { return mustFetchTool(t, &fakeFetcher{err: err}) }, `{"url":"https://example.com","format":"text"}`},
	} {
		owned, err := toolcontract.NewFailure(toolcontract.FailureConfig{
			Kind: toolcontract.FailureKindFailed, Cause: fmt.Errorf("provider: %w", test.sentinel),
			Output: toolcontract.NewTextOutput("Adjust the request."),
		})
		if err != nil {
			t.Fatal(err)
		}
		_, err = invokeTestTool(t.Context(), test.makeTool(owned), test.arguments)
		if failure, ok := toolcontract.ClassifyFailure(err); !ok || failure != owned {
			t.Errorf("provider-owned %v was replaced: %v", test.sentinel, err)
		}
	}
}
