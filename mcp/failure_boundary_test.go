package mcp_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/mcp"
)

func TestMCPPublishesOnlyOneCompleteInvocationFailure(t *testing.T) {
	failure, err := tool.NewFailure(tool.FailureConfig{
		Kind: tool.FailureKindFailed, Cause: errors.New("internal cause"), Output: tool.NewTextOutput("complete failure"),
	})
	if err != nil {
		t.Fatal(err)
	}
	otherFailure, err := tool.NewFailure(tool.FailureConfig{
		Kind: tool.FailureKindFailed, Cause: errors.New("another cause"), Output: tool.NewTextOutput("other failure"),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name     string
		cause    error
		definite bool
	}{
		{name: "complete", cause: failure, definite: true},
		{name: "transparent wrapping", cause: fmt.Errorf("context: %w", failure), definite: true},
		{name: "one joined cause", cause: errors.Join(failure), definite: true},
		{name: "unknown sibling", cause: errors.Join(failure, errors.New("uncertain external operation"))},
		{name: "unknown preceding cause", cause: errors.Join(errors.New("uncertain external operation"), failure)},
		{name: "independent failure", cause: errors.Join(failure, otherFailure)},
	} {
		t.Run(test.name, func(t *testing.T) {
			executable, err := tool.NewFunc(tool.FuncConfig{Name: "execute"}, func(context.Context, struct{}) (string, error) {
				return "", test.cause
			})
			if err != nil {
				t.Fatal(err)
			}
			session, cleanup := connectPair(t, t.Context(), executable)
			defer cleanup()
			remote := discoverTool(t, mcp.ToolSource{Session: session}, mcp.ToolDiscoveryConfig{})
			result, err := invokeTestTool(t.Context(), remote, `{}`)
			if err == nil || len(result.Content) != 0 || len(result.Details) != 0 {
				t.Fatalf("call = %+v, %v, want only an error", result, err)
			}
			observed, definite := tool.ClassifyFailure(err)
			if definite != test.definite {
				t.Fatalf("definite = %t, want %t: %v", definite, test.definite, err)
			}
			if test.definite {
				if text, textOnly := observed.Output().Text(); !textOnly || text != "complete failure" {
					t.Fatalf("failure output = %q, want the published one", text)
				}
				return
			}
			internalError(t, err)
			for _, private := range []string{"complete failure", "uncertain external operation"} {
				if strings.Contains(err.Error(), private) {
					t.Fatalf("call error = %v, want it without %q", err, private)
				}
			}
		})
	}
}
