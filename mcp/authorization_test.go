package mcp_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	sdkmcp "github.com/Tangerg/go-sdk/mcp"

	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/mcp"
)

func TestAuthorizationOutcomeSurvivesMCPBoundary(t *testing.T) {
	inner, err := tool.NewFailure(tool.FailureConfig{
		Kind: tool.FailureKindRejected, Output: tool.NewTextOutput("private dependency output"),
		Cause: errors.New("private policy detail"),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name  string
		cause error
	}{
		{name: "refused"},
		{name: "authorization failed", cause: errors.New("private policy detail")},
		{name: "nested refused dependency", cause: inner},
		{name: "canceled refused dependency", cause: errors.Join(context.DeadlineExceeded, inner)},
	} {
		t.Run(test.name, func(t *testing.T) {
			var executions atomic.Int32
			executable, err := tool.NewFunc(tool.FuncConfig{Name: "inspect"}, func(context.Context, struct{}) (string, error) {
				executions.Add(1)
				return "executed", nil
			})
			if err != nil {
				t.Fatal(err)
			}
			guard, err := tool.NewGuard(tool.GuardConfig{
				Authorizer: tool.AuthorizerFunc(func(context.Context, tool.Authorization) (bool, error) {
					return false, test.cause
				}),
			})
			if err != nil {
				t.Fatal(err)
			}
			binding, err := tool.Bind(tool.Wrap(executable, guard.Call))
			if err != nil {
				t.Fatal(err)
			}
			server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "authorization"}, nil)
			if err = mcp.Register(server, binding); err != nil {
				t.Fatal(err)
			}
			session, cleanup := connectServer(t, t.Context(), server)
			defer cleanup()
			remote := discoverTool(t, mcp.ToolSource{Session: session}, mcp.ToolDiscoveryConfig{})
			_, err = invokeTestTool(t.Context(), remote, `{}`)
			if got := executions.Load(); got != 0 {
				t.Fatalf("the refused tool ran %d times", got)
			}
			if err == nil || strings.Contains(err.Error(), "private") {
				t.Fatalf("call error = %v, want one without private details", err)
			}
			failure, definite := errors.AsType[*tool.Failure](err)
			if test.cause != nil {
				if definite {
					t.Fatalf("undecided authorization became a definite tool result: %v", err)
				}
				internalError(t, err)
				return
			}
			if !definite || failure.Kind() != tool.FailureKindFailed {
				t.Fatalf("call error = %v, want a definite failure", err)
			}
			if text, textOnly := failure.Output().Text(); !textOnly || text != `tool "inspect" is not authorized` {
				t.Fatalf("failure output = %q, want the refusal", text)
			}
		})
	}
}

func TestInvalidFailureCannotBecomeRemoteDefiniteOutcome(t *testing.T) {
	for _, invalid := range []*tool.Failure{nil, {}} {
		executable, err := tool.NewFunc(tool.FuncConfig{Name: "invalid"}, func(context.Context, struct{}) (string, error) {
			return "", invalid
		})
		if err != nil {
			t.Fatal(err)
		}
		session, cleanup := connectPair(t, t.Context(), executable)
		remote := discoverTool(t, mcp.ToolSource{Session: session}, mcp.ToolDiscoveryConfig{})
		_, err = invokeTestTool(t.Context(), remote, `{}`)
		if _, definite := errors.AsType[*tool.Failure](err); definite {
			t.Fatalf("invalid failure became definite: %v", err)
		}
		internalError(t, err)
		cleanup()
	}
}
