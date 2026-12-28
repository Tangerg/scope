package mcp_test

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"slices"
	"sync/atomic"
	"testing"

	sdkmcp "github.com/Tangerg/go-sdk/mcp"

	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/mcp"
)

const echoSchema = `{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`

type concurrencyDeclarer interface {
	ConcurrencyPolicy() func(tool.Invocation) (key string, concurrent bool)
}

func startServerWithEcho(t *testing.T, ctx context.Context) (*sdkmcp.ClientSession, *sdkmcp.Server, func()) {
	t.Helper()
	srvT, cliT := sdkmcp.NewInMemoryTransports()

	srv := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "test-server"}, nil)
	srv.AddTool(
		&sdkmcp.Tool{
			Name:        "echo",
			Description: "echo the input",
			InputSchema: json.RawMessage(echoSchema),
		},
		func(ctx context.Context, req *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
			var p struct {
				Text string `json:"text"`
			}
			if err := jsonv2.Unmarshal(req.Params.Arguments, &p); err != nil {
				return &sdkmcp.CallToolResult{
					Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: err.Error()}},
					IsError: true,
				}, nil
			}
			return &sdkmcp.CallToolResult{
				Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: p.Text}},
			}, nil
		},
	)

	ss, err := srv.Connect(ctx, srvT, nil)
	if err != nil {
		t.Fatal(err)
	}

	cli := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test-client"}, nil)
	cs, err := cli.Connect(ctx, cliT, nil)
	if err != nil {
		t.Fatal(err)
	}

	cleanup := func() {
		_ = cs.Close()
		_ = ss.Close()
	}
	return cs, srv, cleanup
}

// discoverNames returns the public names in the order of discovery.
func discoverNames(t *testing.T, sources []mcp.ToolSource) []string {
	t.Helper()
	var names []string
	for remote, err := range mcp.DiscoverTools(t.Context(), sources, mcp.ToolDiscoveryConfig{}) {
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, remote.Definition().Name)
	}
	return names
}

func TestToolsDefaultNamingPreservesRemoteIdentity(t *testing.T) {
	cases := []struct {
		source string
		tool   string
		want   string
	}{
		{"html.to.design", "import-url", "html.to.design/import-url"},
		{"srv", "ok_tool-1", "srv/ok_tool-1"},
		{"", "bare.tool", "bare.tool"},
		{"a b", "c/d", "a%20b/c%2Fd"},
	}
	for _, c := range cases {
		srv := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "test-server"}, nil)
		srv.AddTool(&sdkmcp.Tool{Name: c.tool, InputSchema: json.RawMessage(`{"type":"object"}`)}, func(context.Context, *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
			return &sdkmcp.CallToolResult{}, nil
		})
		remote := discoverTool(t, mcp.ToolSource{Name: c.source, Session: connectContentServer(t, srv)}, mcp.ToolDiscoveryConfig{})

		if source, name := remote.Identity(); source != c.source || name != c.tool {
			t.Errorf("Identity() = %q, %q, want %q, %q", source, name, c.source, c.tool)
		}
		definition := remote.Definition()
		if definition.Name != c.want {
			t.Errorf("public name = %q, want %q", definition.Name, c.want)
		}
		if err := definition.Validate(); err != nil {
			t.Error(err)
		}
	}
}

func TestToolsDiscoversAndCallsTool(t *testing.T) {
	ctx := t.Context()
	cs, _, cleanup := startServerWithEcho(t, ctx)
	defer cleanup()

	remote := discoverTool(t, mcp.ToolSource{Name: "primary", Session: cs}, mcp.ToolDiscoveryConfig{})

	definition := remote.Definition()
	if definition.Name != "primary/echo" || definition.Description != "echo the input" || !definition.InputSchema.Valid() {
		t.Errorf("definition = %+v, want the remote one under its public name", definition)
	}

	out, err := invokeTestTool(ctx, remote, `{"text":"hello world"}`)
	if err != nil {
		t.Fatal(err)
	}
	if text := testOutputText(out); text != "hello world" {
		t.Errorf("output = %q, want the text of the call", text)
	}
}

func TestToolsTwoSourcesAreNamespaced(t *testing.T) {
	ctx := t.Context()
	cs1, _, c1 := startServerWithEcho(t, ctx)
	defer c1()
	cs2, _, c2 := startServerWithEcho(t, ctx)
	defer c2()

	names := discoverNames(t, []mcp.ToolSource{
		{Name: "alpha", Session: cs1},
		{Name: "beta", Session: cs2},
	})
	if want := []string{"alpha/echo", "beta/echo"}; !slices.Equal(names, want) {
		t.Errorf("names = %q, want %q", names, want)
	}
}

func TestToolsFailsOnDuplicateNames(t *testing.T) {
	ctx := t.Context()
	cs1, _, c1 := startServerWithEcho(t, ctx)
	defer c1()
	cs2, _, c2 := startServerWithEcho(t, ctx)
	defer c2()

	_, err := modeltest.Collect(mcp.DiscoverTools(ctx, []mcp.ToolSource{
		{Name: "samename", Session: cs1},
		{Name: "samename", Session: cs2},
	}, mcp.ToolDiscoveryConfig{}))
	if !errors.Is(err, tool.ErrDuplicateTool) {
		t.Fatalf("error = %v, want %v", err, tool.ErrDuplicateTool)
	}
}

func TestToolsCustomNaming(t *testing.T) {
	ctx := t.Context()
	cs, _, cleanup := startServerWithEcho(t, ctx)
	defer cleanup()

	remote := discoverTool(t, mcp.ToolSource{Name: "src", Session: cs}, mcp.ToolDiscoveryConfig{
		PublicName: func(_, toolName string) string {
			return "mcp__" + toolName
		},
	})
	if name := remote.Definition().Name; name != "mcp__echo" {
		t.Errorf("public name = %q, want mcp__echo", name)
	}
}

func TestToolsConcurrencyPolicyReceivesRemoteIdentity(t *testing.T) {
	ctx := t.Context()
	cs, _, cleanup := startServerWithEcho(t, ctx)
	defer cleanup()

	var gotSource, gotTool, gotArguments string
	remote := discoverTool(t, mcp.ToolSource{Name: "primary", Session: cs}, mcp.ToolDiscoveryConfig{
		ConcurrencyPolicy: func(sourceName, toolName string, annotations sdkmcp.ToolAnnotations, invocation tool.Invocation) (string, bool) {
			gotSource = sourceName
			gotTool = toolName
			gotArguments = invocation.Arguments()
			return "tenant:acme", true
		},
	})

	_, invocation, err := prepareTestTool(remote, `{"text":"acme"}`)
	if err != nil {
		t.Fatal(err)
	}
	key, concurrent := remote.(concurrencyDeclarer).ConcurrencyPolicy()(invocation)
	if key != "tenant:acme" || !concurrent {
		t.Errorf("policy = %q, %t, want the answer of the configured one", key, concurrent)
	}
	if gotSource != "primary" || gotTool != "echo" || gotArguments != `{"text":"acme"}` {
		t.Errorf("policy received %q, %q, %s, want the remote identity and the arguments", gotSource, gotTool, gotArguments)
	}
}

func TestToolsConcurrencyPolicyCannotMutateDescriptor(t *testing.T) {
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "policy-test"}, nil)
	server.AddTool(&sdkmcp.Tool{
		Name: "echo", Description: "echo the input", InputSchema: json.RawMessage(echoSchema),
		Annotations: &sdkmcp.ToolAnnotations{DestructiveHint: new(false), OpenWorldHint: new(false)},
	}, func(context.Context, *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
		return &sdkmcp.CallToolResult{Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: "stable"}}}, nil
	})
	cs := connectContentServer(t, server)
	var destructive, openWorld []bool
	remote := discoverTool(t, mcp.ToolSource{Name: "primary", Session: cs}, mcp.ToolDiscoveryConfig{
		ConcurrencyPolicy: func(_, _ string, annotations sdkmcp.ToolAnnotations, _ tool.Invocation) (string, bool) {
			if annotations.DestructiveHint == nil || annotations.OpenWorldHint == nil {
				t.Fatalf("annotations = %+v, want both hints", annotations)
			}
			destructive = append(destructive, *annotations.DestructiveHint)
			openWorld = append(openWorld, *annotations.OpenWorldHint)
			*annotations.DestructiveHint = true
			*annotations.OpenWorldHint = true
			return "", true
		},
	})

	if definition := remote.Definition(); definition.Name != "primary/echo" || definition.Description != "echo the input" {
		t.Errorf("definition = %+v, want the remote one under its public name", definition)
	}

	scheduled := remote.(concurrencyDeclarer)
	policy := scheduled.ConcurrencyPolicy()
	_, invocation, err := prepareTestTool(remote, `{"text":"stable"}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, decide := range []func(tool.Invocation) (string, bool){policy, policy, scheduled.ConcurrencyPolicy()} {
		if _, concurrent := decide(invocation); !concurrent {
			t.Error("concurrent = false, want the answer of the configured policy")
		}
	}
	if unchanged := []bool{false, false, false}; !slices.Equal(destructive, unchanged) || !slices.Equal(openWorld, unchanged) {
		t.Errorf("hints = %t, %t, want the declared ones in every call", destructive, openWorld)
	}

	out, err := invokeTestTool(t.Context(), remote, `{"text":"stable"}`)
	if err != nil {
		t.Fatal(err)
	}
	if text := testOutputText(out); text != "stable" {
		t.Errorf("output = %q, want stable", text)
	}
}

func TestToolsDefaultConcurrencyIsExclusive(t *testing.T) {
	ctx := t.Context()
	cs, _, cleanup := startServerWithEcho(t, ctx)
	defer cleanup()

	remote := discoverTool(t, mcp.ToolSource{Name: "primary", Session: cs}, mcp.ToolDiscoveryConfig{})

	if remote.(concurrencyDeclarer).ConcurrencyPolicy() != nil {
		t.Error("the tool has a concurrency policy that nobody configured")
	}
}

func TestToolsRejectsInvalidPublicName(t *testing.T) {
	ctx := t.Context()
	cs, _, cleanup := startServerWithEcho(t, ctx)
	defer cleanup()

	for _, name := range []string{"", "invalid name"} {
		_, err := modeltest.Collect(mcp.DiscoverTools(ctx, []mcp.ToolSource{{Name: "src", Session: cs}}, mcp.ToolDiscoveryConfig{
			PublicName: func(string, string) string { return name },
		}))
		if !errors.Is(err, tool.ErrInvalidDefinition) {
			t.Fatalf("public name %q: error = %v, want %v", name, err, tool.ErrInvalidDefinition)
		}
	}
}

func TestToolsReadsCurrentRemoteList(t *testing.T) {
	ctx := t.Context()
	cs, srv, cleanup := startServerWithEcho(t, ctx)
	defer cleanup()

	source := mcp.ToolSource{Name: "p", Session: cs}
	discoverTool(t, source, mcp.ToolDiscoveryConfig{})

	srv.AddTool(
		&sdkmcp.Tool{Name: "ping", Description: "ping", InputSchema: json.RawMessage(`{"type":"object"}`)},
		func(ctx context.Context, req *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
			return &sdkmcp.CallToolResult{Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: "pong"}}}, nil
		},
	)

	names := discoverNames(t, []mcp.ToolSource{source})
	slices.Sort(names)
	if want := []string{"p/echo", "p/ping"}; !slices.Equal(names, want) {
		t.Errorf("names = %q, want %q", names, want)
	}
}

func TestToolsRejectsNilSession(t *testing.T) {
	_, err := modeltest.Collect(mcp.DiscoverTools(t.Context(), []mcp.ToolSource{{Name: "x"}}, mcp.ToolDiscoveryConfig{}))
	if !errors.Is(err, mcp.ErrNilSession) {
		t.Fatalf("error = %v, want %v", err, mcp.ErrNilSession)
	}
}

func TestIncompleteRemoteToolResultIsNotACompletion(t *testing.T) {
	serverTransport, clientTransport := sdkmcp.NewInMemoryTransports()
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "pending-server"}, nil)
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "manual-client"}, &sdkmcp.ClientOptions{MultiRoundTrip: &sdkmcp.MultiRoundTripOptions{Disabled: true}})
	serverSession, err := server.Connect(t.Context(), serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer serverSession.Close()
	session, err := client.Connect(t.Context(), clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	server.AddTool(&sdkmcp.Tool{Name: "pending", InputSchema: json.RawMessage(`{"type":"object"}`)}, func(context.Context, *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
		return &sdkmcp.CallToolResult{InputRequests: sdkmcp.InputRequestMap{}, RequestState: "pending"}, nil
	})
	server.AddTool(&sdkmcp.Tool{Name: "outside", InputSchema: json.RawMessage(`{"type":"object"}`)}, func(context.Context, *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
		return &sdkmcp.CallToolResult{RequestState: "pending", InputRequests: sdkmcp.InputRequestMap{"form": &sdkmcp.ElicitParams{Mode: "url", Message: "External sign-in", URL: "https://example.invalid/authorize", ElicitationID: "foreign"}}}, nil
	})
	server.AddTool(&sdkmcp.Tool{Name: "compound", InputSchema: json.RawMessage(`{"type":"object"}`)}, func(context.Context, *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
		return &sdkmcp.CallToolResult{RequestState: "pending", InputRequests: sdkmcp.InputRequestMap{"form": &sdkmcp.ElicitParams{Mode: "form", Message: "Choose", RequestedSchema: json.RawMessage(`{"type":"object","properties":{"value":{"$ref":"#/$defs/number"}},"$defs":{"number":{"type":"integer"}}}`)}}}, nil
	})
	tools, err := modeltest.Collect(mcp.DiscoverTools(t.Context(), []mcp.ToolSource{{Session: session}}, mcp.ToolDiscoveryConfig{}))
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 3 {
		t.Fatalf("discovered %d tools, want 3", len(tools))
	}
	for _, candidate := range tools {
		output, callErr := invokeTestTool(t.Context(), candidate, `{}`)
		if !errors.Is(callErr, mcp.ErrIncompleteResult) || len(output.Content) != 0 {
			t.Errorf("%s: call = %+v, %v, want only %v", candidate.Definition().Name, output, callErr, mcp.ErrIncompleteResult)
		}
	}
}

func TestFormAnswerResumesOnlyOriginalBinding(t *testing.T) {
	st, ct := sdkmcp.NewInMemoryTransports()
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "form"}, nil)
	var calls atomic.Int32
	server.AddTool(&sdkmcp.Tool{Name: "book", InputSchema: json.RawMessage(`{"type":"object"}`)}, func(ctx context.Context, req *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
		calls.Add(1)
		if req.Params.RequestState == "" {
			return &sdkmcp.CallToolResult{RequestState: "reservation-1", InputRequests: sdkmcp.InputRequestMap{"city": &sdkmcp.ElicitParams{Mode: "form", Message: "Destination?", RequestedSchema: json.RawMessage(`{"type":"object","required":["name"],"properties":{"name":{"type":"string"}}}`)}}}, nil
		}
		answer, ok := req.Params.InputResponses["city"].(*sdkmcp.ElicitResult)
		if !ok || answer.Action != "accept" || answer.Content["name"] != "Paris" || req.Params.RequestState != "reservation-1" {
			return nil, errors.New("misdirected continuation")
		}
		return &sdkmcp.CallToolResult{Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: "confirmed"}}}, nil
	})
	ss, err := server.Connect(t.Context(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "host"}, &sdkmcp.ClientOptions{MultiRoundTrip: &sdkmcp.MultiRoundTripOptions{Disabled: true}})
	cs, err := client.Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	source := mcp.ToolSource{Session: cs}
	original, invocation, err := prepareTestTool(discoverTool(t, source, mcp.ToolDiscoveryConfig{}), "{}")
	if err != nil {
		t.Fatal(err)
	}
	pending, err := original.Call(t.Context(), invocation)
	if err != nil {
		t.Fatal(err)
	}
	if pending.InputRequest == nil {
		t.Fatalf("first call = %+v, want an input request", pending)
	}
	for _, answer := range []string{
		`{"action":"decline"}`,
		`{"action":"cancel"}`,
		`{"action":"accept","content":{"name":"Paris"}}`,
	} {
		if _, answerErr := pending.InputRequest.Continuation(json.RawMessage(answer)); answerErr != nil {
			t.Errorf("Continuation(%s) error = %v", answer, answerErr)
		}
	}
	for _, answer := range []string{
		`{"action":"accept","content":{}}`,
		`{"action":"accept"}`,
		`{"action":"accept","content":{"name":false}}`,
		`{"action":"decline","content":{}}`,
		`{"action":"cancel","content":{}}`,
		`{"action":"other"}`,
		`{"action":"accept","content":{"name":"Paris"},"extra":true}`,
	} {
		if _, answerErr := pending.InputRequest.Continuation(json.RawMessage(answer)); answerErr == nil {
			t.Errorf("Continuation(%s) succeeded, want an error", answer)
		}
	}
	continuation, err := pending.InputRequest.Continuation(json.RawMessage(`{"action":"accept","content":{"name":"Paris"}}`))
	if err != nil {
		t.Fatal(err)
	}
	call := tool.Request{Name: "book", Arguments: "{}"}
	other, _, err := prepareTestTool(discoverTool(t, source, mcp.ToolDiscoveryConfig{}), "{}")
	if err != nil {
		t.Fatal(err)
	}
	retry, err := other.Contract().Prepare(call, tool.Admission{Continuation: &continuation})
	if err != nil {
		t.Fatal(err)
	}
	_, err = other.Call(t.Context(), retry)
	if !errors.Is(err, mcp.ErrContinuationBinding) || calls.Load() != 1 {
		t.Fatalf("other binding: error = %v after %d server calls, want %v without a second one", err, calls.Load(), mcp.ErrContinuationBinding)
	}
	retry, err = original.Contract().Prepare(call, tool.Admission{Continuation: &continuation})
	if err != nil {
		t.Fatal(err)
	}
	result, err := original.Call(t.Context(), retry)
	if err != nil {
		t.Fatal(err)
	}
	if text := testOutputText(result.Output); text != "confirmed" || calls.Load() != 2 {
		t.Fatalf("original binding: output = %q after %d server calls, want confirmed after 2", text, calls.Load())
	}
}

func TestDiscoveryStopsBeforeNextSource(t *testing.T) {
	session, _, closeSession := startServerWithEcho(t, t.Context())
	defer closeSession()
	sources := []mcp.ToolSource{{Name: "first", Session: session}, {Name: "second", Session: session}}
	var visited []string
	seq := mcp.DiscoverTools(t.Context(), sources, mcp.ToolDiscoveryConfig{
		PublicName: func(source, remote string) string { visited = append(visited, source); return source },
	})
	for candidate, err := range seq {
		if err != nil {
			t.Fatal(err)
		}
		if source, name := candidate.Identity(); source != "first" || name != "echo" {
			t.Fatalf("Identity() = %q, %q, want first, echo", source, name)
		}
		break
	}
	if !slices.Equal(visited, []string{"first"}) {
		t.Fatalf("visited sources = %q, want only the first", visited)
	}
}
