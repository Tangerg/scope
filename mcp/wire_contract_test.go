package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Tangerg/scope/jsonschema"

	sdkmcp "github.com/Tangerg/go-sdk/mcp"
	"golang.org/x/oauth2"

	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/tool"
	scopemcp "github.com/Tangerg/scope/mcp"
)

const wireMCPVersion = "2026-07-28"

// Independent wire JSON prevents SDK encoder/decoder bugs from canceling out.
type wireMCPPeer struct {
	credentials *wireCredentials
	t           *testing.T
	descriptor  string
	call        func(json.RawMessage) string
}

func (w wireMCPPeer) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPost {
		writer.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var message struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := jsonv2.UnmarshalRead(request.Body, &message); err != nil {
		w.t.Error(err)
		writer.WriteHeader(http.StatusBadRequest)
		return
	}
	if len(message.ID) == 0 {
		writer.WriteHeader(http.StatusAccepted)
		return
	}
	var result string
	switch message.Method {
	case "server/discover":
		result = fmt.Sprintf(`{"supportedVersions":[%q],"capabilities":{"tools":{}},"_meta":{"io.modelcontextprotocol/serverInfo":{"name":"wire-peer","version":"1"}}}`, wireMCPVersion)
	case "tools/list":
		result = `{"tools":[` + w.descriptor + `]}`
	case "tools/call":
		result = w.call(message.Params)
	default:
		w.t.Errorf("unexpected method %q", message.Method)
		writer.WriteHeader(http.StatusBadRequest)
		return
	}
	writer.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprintf(writer, `{"jsonrpc":"2.0","id":%s,"result":%s}`, message.ID, result)
}

func connectWireMCP(t *testing.T, peer wireMCPPeer) *sdkmcp.ClientSession {
	t.Helper()
	server := httptest.NewServer(peer)
	t.Cleanup(server.Close)
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "scope-client", Version: "1"}, &sdkmcp.ClientOptions{MultiRoundTrip: &sdkmcp.MultiRoundTripOptions{Disabled: true}})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	transport := &sdkmcp.StreamableClientTransport{Endpoint: server.URL, HTTPClient: server.Client(), MaxRetries: -1, DisableStandaloneSSE: true}
	if peer.credentials != nil {
		transport.OAuthHandler = peer.credentials
	}
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := session.Close(); err != nil {
			t.Error(err)
		}
	})
	return session
}

func orderedStructuredContent(t *testing.T, raw []byte) string {
	t.Helper()
	if len(raw) == 0 {
		return ""
	}
	value := jsontext.Value(bytes.Clone(raw))
	// Object order is immaterial; raw formatting must retain exact numbers.
	if err := value.Format(jsontext.ReorderRawObjects(true)); err != nil {
		t.Fatal(err)
	}
	return string(value)
}

func TestStructuredContentComparisonPreservesValues(t *testing.T) {
	for _, test := range []struct {
		name, want, got string
		equal           bool
	}{
		{
			name:  "object members may reorder recursively",
			want:  `{"n":18446744073709551615,"fraction":0.12345678901234567890123456789,"nested":[{"b":2,"a":1}]}`,
			got:   `{"nested":[{"a":1,"b":2}],"fraction":0.12345678901234567890123456789,"n":18446744073709551615}`,
			equal: true,
		},
		{name: "integer precision", want: `{"n":9007199254740993}`, got: `{"n":9007199254740992}`},
		{name: "fraction precision", want: `{"n":0.12345678901234567890123456789}`, got: `{"n":0.12345678901234567890123456788}`},
		{name: "null is present", want: "", got: "null"},
		{name: "empty object is present", want: "", got: `{}`},
		{name: "empty array is present", want: "", got: `[]`},
		{name: "object member is present", want: `{"n":null}`, got: `{}`},
		{name: "array order", want: `[null,9007199254740993]`, got: `[9007199254740993,null]`},
	} {
		t.Run(test.name, func(t *testing.T) {
			equal := orderedStructuredContent(t, []byte(test.want)) == orderedStructuredContent(t, []byte(test.got))
			if equal != test.equal {
				t.Fatalf("structured content equality = %t, want %t: %s versus %s", equal, test.equal, test.want, test.got)
			}
		})
	}
}

func TestWireStructuredContentAndFailureAreLossless(t *testing.T) {
	for _, payload := range []string{"", "null", "9007199254740993", `{"n":18446744073709551615,"fraction":0.12345678901234567890123456789}`, `{"outer":{"n":9007199254740993,"fraction":0.12345678901234567890123456789},"array":[null,{"z":1,"a":2}]}`, `[null,9007199254740993]`, "false", `"text"`} {
		for _, failed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/error=%t", payload, failed), func(t *testing.T) {
				session := connectWireMCP(t, wireMCPPeer{t: t, descriptor: `{"name":"probe","inputSchema":{"type":"object","properties":{"n":{"type":"integer"}},"required":["n"]}}`, call: func(encoded json.RawMessage) string {
					var params struct {
						Arguments struct {
							N json.RawMessage `json:"n"`
						} `json:"arguments"`
						Meta struct {
							N json.RawMessage `json:"n"`
						} `json:"_meta"`
					}
					if err := jsonv2.Unmarshal(encoded, &params); err != nil {
						t.Error(err)
					}
					if string(params.Arguments.N) != "9007199254740993" || string(params.Meta.N) != "9007199254740993" {
						t.Errorf("request numbers changed: %s", encoded)
					}
					result := fmt.Sprintf(`{"resultType":"complete","content":[{"type":"text","text":"visible","_meta":{"scope/content":{"metadata":{"record":9007199254740993}}}}],"isError":%t`, failed)
					if payload != "" {
						result += `,"structuredContent":` + payload
					}
					return result + `}`
				}})
				tools, err := modeltest.Collect(scopemcp.DiscoverTools(t.Context(), []scopemcp.ToolSource{{Name: "wire", Session: session}}, scopemcp.ToolDiscoveryConfig{RequestMeta: func(context.Context, tool.Invocation) sdkmcp.Meta {
					return sdkmcp.Meta{"n": json.RawMessage(`9007199254740993`)}
				}}))
				if err != nil {
					t.Fatal(err)
				}
				if len(tools) != 1 {
					t.Fatalf("tools = %d", len(tools))
				}
				output, callErr := invokeTestTool(t.Context(), tools[0], `{"n":9007199254740993}`)
				if failed {
					failure, ok := errors.AsType[*tool.Failure](callErr)
					if !ok || failure.Kind() != tool.FailureKindFailed {
						t.Fatalf("error = %v; want definite failure", callErr)
					}
					output = failure.Output()
				} else if callErr != nil {
					t.Fatal(callErr)
				}
				if orderedStructuredContent(t, output.Details) != orderedStructuredContent(t, []byte(payload)) || len(output.Content) != 1 || output.Content[0].Text != "visible" || string(output.Content[0].Metadata.Raw("record")) != "9007199254740993" {
					t.Fatalf("wire result changed: %+v", output)
				}
			})
		}
	}
}

func TestWireFailurePreservesEmptyOutput(t *testing.T) {
	session := connectWireMCP(t, wireMCPPeer{t: t, descriptor: `{"name":"probe","inputSchema":{"type":"object"}}`, call: func(json.RawMessage) string { return `{"resultType":"complete","isError":true,"content":[]}` }})
	tools, err := modeltest.Collect(scopemcp.DiscoverTools(t.Context(), []scopemcp.ToolSource{{Session: session}}, scopemcp.ToolDiscoveryConfig{}))
	if err != nil || len(tools) != 1 {
		t.Fatalf("discover tools: %v, %v", tools, err)
	}
	_, err = invokeTestTool(t.Context(), tools[0], "{}")
	failure, ok := tool.ClassifyFailure(err)
	if !ok || failure.Kind() != tool.FailureKindFailed || failure.Cause() != nil || len(failure.Output().Content) != 0 || len(failure.Output().Details) != 0 {
		t.Fatalf("unexpected remote outcome: %#v, %v", failure, err)
	}
}

func TestContradictoryToolResultIsNotAnOutcome(t *testing.T) {
	session := connectWireMCP(t, wireMCPPeer{t: t, descriptor: `{"name":"probe","inputSchema":{"type":"object"}}`, call: func(json.RawMessage) string {
		return `{"resultType":"input_required","inputRequests":{},"content":[{"type":"text","text":"unfinished"}],"isError":true}`
	}})
	tools, err := modeltest.Collect(scopemcp.DiscoverTools(t.Context(), []scopemcp.ToolSource{{Session: session}}, scopemcp.ToolDiscoveryConfig{}))
	if err != nil || len(tools) != 1 {
		t.Fatalf("discover tools: %v, %v", tools, err)
	}
	output, err := invokeTestTool(t.Context(), tools[0], "{}")
	if _, failure := tool.ClassifyFailure(err); err == nil || failure || errors.Is(err, scopemcp.ErrIncompleteResult) || len(output.Content) != 0 || len(output.Details) != 0 {
		t.Fatalf("contradictory result yielded %+v, %v", output, err)
	}
}

func TestWireInputRequiredIsNotACompletion(t *testing.T) {
	const state = "opaque-state/9007199254740993"
	session := connectWireMCP(t, wireMCPPeer{t: t, descriptor: `{"name":"probe","inputSchema":{"type":"object"}}`, call: func(encoded json.RawMessage) string {
		var params struct {
			State string `json:"requestState"`
		}
		if err := jsonv2.Unmarshal(encoded, &params); err != nil {
			t.Error(err)
		}
		if params.State == "" {
			return `{"resultType":"input_required","inputRequests":{},"requestState":"` + state + `"}`
		}
		if params.State != state {
			t.Errorf("state = %q", params.State)
		}
		return `{"resultType":"complete","content":[],"structuredContent":{"n":9007199254740993}}`
	}})
	tools, err := modeltest.Collect(scopemcp.DiscoverTools(t.Context(), []scopemcp.ToolSource{{Session: session}}, scopemcp.ToolDiscoveryConfig{}))
	if err != nil {
		t.Fatal(err)
	}
	output, err := invokeTestTool(t.Context(), tools[0], `{}`)
	if !errors.Is(err, scopemcp.ErrIncompleteResult) || len(output.Content) != 0 || len(output.Details) != 0 {
		t.Fatalf("incomplete result = %+v, %v", output, err)
	}
	pending, err := session.CallTool(t.Context(), &sdkmcp.CallToolParams{Name: "probe", Arguments: json.RawMessage(`{}`)})
	if err != nil || !pending.NeedsInput() || pending.RequestState != state {
		t.Fatalf("pending = %+v, %v", pending, err)
	}
	complete, err := session.CallTool(t.Context(), &sdkmcp.CallToolParams{Name: "probe", Arguments: json.RawMessage(`{}`), RequestState: pending.RequestState})
	if err != nil || complete.NeedsInput() {
		t.Fatalf("complete = %+v, %v", complete, err)
	}
	encoded, err := jsonv2.Marshal(complete.StructuredContent)
	if err != nil || string(encoded) != `{"n":9007199254740993}` {
		t.Fatalf("completed value = %s, %v", encoded, err)
	}
}

func TestWireRegistrationPreservesArgumentsSchemaAndResults(t *testing.T) {
	for _, payload := range []string{"", "null", `{"n":9007199254740993,"fraction":0.12345678901234567890123456789}`} {
		t.Run(payload, func(t *testing.T) {
			const schema = `{"type":"object","properties":{"n":{"type":"integer","const":9007199254740993}},"required":["n"]}`
			received := make(chan string, 1)
			executable := testTool{definition: tool.Definition{Name: "probe", InputSchema: jsonschema.MustParse(json.RawMessage(schema))}, call: func(ctx context.Context, invocation tool.Invocation) (tool.Output, error) {
				received <- string(invocation.Arguments())
				if payload == "" {
					return tool.Output{}, nil
				}
				return tool.NewJSONOutput(json.RawMessage(payload))
			}}
			server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "scope-server", Version: "1"}, nil)
			if err := registerTestTools(server, executable); err != nil {
				t.Fatal(err)
			}
			transport := httptest.NewServer(sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return server }, &sdkmcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
			t.Cleanup(transport.Close)
			post := func(body string) json.RawMessage {
				request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, transport.URL, bytes.NewBufferString(body))
				if err != nil {
					t.Fatal(err)
				}
				request.Header.Set("Content-Type", "application/json")
				request.Header.Set("Accept", "application/json, text/event-stream")
				request.Header.Set("Mcp-Protocol-Version", wireMCPVersion)
				var routing struct {
					Method string `json:"method"`
					Params struct {
						Name string `json:"name"`
					} `json:"params"`
				}
				if decodeErr := jsonv2.Unmarshal([]byte(body), &routing); decodeErr != nil {
					t.Fatal(decodeErr)
				}
				request.Header.Set("Mcp-Method", routing.Method)
				if routing.Params.Name != "" {
					request.Header.Set("Mcp-Name", routing.Params.Name)
				}
				client := &http.Client{Timeout: 5 * time.Second}
				response, err := client.Do(request)
				if err != nil {
					t.Fatal(err)
				}
				defer response.Body.Close()
				encoded, err := io.ReadAll(response.Body)
				if err != nil {
					t.Fatal(err)
				}
				var envelope struct {
					Result json.RawMessage `json:"result"`
					Error  json.RawMessage `json:"error"`
				}
				if err := jsonv2.Unmarshal(encoded, &envelope); err != nil {
					t.Fatal(err)
				}
				if response.StatusCode != http.StatusOK || len(envelope.Error) != 0 {
					t.Fatalf("wire response: %d, %s", response.StatusCode, encoded)
				}
				return envelope.Result
			}
			listed := post(fmt.Sprintf(`{"jsonrpc":"2.0","id":"list","method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":%q,"io.modelcontextprotocol/clientCapabilities":{}}}}`, wireMCPVersion))
			if !bytes.Contains(listed, []byte(`9007199254740993`)) {
				t.Fatalf("schema lost precision: %s", listed)
			}
			encoded := post(fmt.Sprintf(`{"jsonrpc":"2.0","id":"call","method":"tools/call","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":%q,"io.modelcontextprotocol/clientCapabilities":{}},"name":"probe","arguments":{"n":9007199254740993}}}`, wireMCPVersion))
			select {
			case arguments := <-received:
				if arguments != `{"n":9007199254740993}` {
					t.Fatalf("arguments = %s", arguments)
				}
			default:
				t.Fatal("validated arguments did not reach the tool")
			}
			var result struct {
				Structured json.RawMessage `json:"structuredContent"`
				IsError    bool            `json:"isError"`
			}
			if err := jsonv2.Unmarshal(encoded, &result); err != nil {
				t.Fatal(err)
			}
			if result.IsError || orderedStructuredContent(t, result.Structured) != orderedStructuredContent(t, []byte(payload)) {
				t.Fatalf("structured content changed: %s", encoded)
			}
		})
	}
}

func TestWireNativeMetadataThroughDiscoveryAndRegistration(t *testing.T) {
	const exact = `{"integer":9007199254740993,"uint":18446744073709551615,"fraction":0.12345678901234567890123456789,"nested":[null,{},[],{"n":-9007199254740993}]}`
	meta := `"_meta":{"native":` + exact + `}`
	contents := `[` +
		`{"type":"text","text":"hello",` + meta + `},` +
		`{"type":"image","mimeType":"image/png","data":"AQ==",` + meta + `},` +
		`{"type":"audio","mimeType":"audio/wav","data":"AQ==",` + meta + `},` +
		`{"type":"resource_link","name":"probe","uri":"https://example.com/a.pdf","mimeType":"application/pdf",` + meta + `},` +
		`{"type":"resource","resource":{"uri":"file:///a","text":"hello",` + meta + `},` + meta + `},` +
		`{"type":"resource","resource":{"uri":"file:///a.png","mimeType":"image/png","blob":"AQ==",` + meta + `},` + meta + `}]`
	session := connectWireMCP(t, wireMCPPeer{t: t, descriptor: `{"name":"probe","inputSchema":{"type":"object"}}`, call: func(params json.RawMessage) string {
		var request struct {
			Meta map[string]json.RawMessage `json:"_meta"`
		}
		if err := jsonv2.Unmarshal(params, &request); err != nil {
			t.Error(err)
		}
		if orderedStructuredContent(t, request.Meta["native"]) != orderedStructuredContent(t, []byte(exact)) {
			t.Errorf("request metadata changed: %s", params)
		}
		return `{"resultType":"complete","content":` + contents + `}`
	}})
	tools, err := modeltest.Collect(scopemcp.DiscoverTools(t.Context(), []scopemcp.ToolSource{{Session: session}}, scopemcp.ToolDiscoveryConfig{RequestMeta: func(context.Context, tool.Invocation) sdkmcp.Meta {
		return sdkmcp.Meta{"native": json.RawMessage(exact)}
	}}))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	output, err := invokeTestTool(ctx, tools[0], `{}`)
	if err != nil {
		t.Fatal(err)
	}
	proxy := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "proxy"}, nil)
	if registerErr := registerTestTools(proxy, tools[0]); registerErr != nil {
		t.Fatal(registerErr)
	}
	proxySession := connectContentServer(t, proxy)
	result, err := proxySession.CallTool(ctx, &sdkmcp.CallToolParams{Name: "probe", Arguments: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := jsonv2.Marshal(result.Content)
	if err != nil {
		t.Fatal(err)
	}
	if orderedStructuredContent(t, encoded) != orderedStructuredContent(t, []byte(contents)) {
		t.Fatalf("native content changed: %s", encoded)
	}
	for index, content := range result.Content {
		messages, err := scopemcp.PromptMessagesToChat([]*sdkmcp.PromptMessage{{Role: "user", Content: content}})
		if err != nil {
			t.Fatal(err)
		}
		got, err := jsonv2.Marshal(messages[0].Parts[0].Metadata)
		if err != nil {
			t.Fatal(err)
		}
		want, err := jsonv2.Marshal(output.Content[index].Metadata)
		if err != nil {
			t.Fatal(err)
		}
		if orderedStructuredContent(t, got) != orderedStructuredContent(t, want) {
			t.Fatalf("prompt metadata changed: %s", got)
		}
	}
}

type wireCredentials struct {
	refusal error
}

func (w *wireCredentials) TokenSource(context.Context) (oauth2.TokenSource, error) {
	return nil, w.refusal
}

func (w *wireCredentials) Authorize(context.Context, *http.Request, *http.Response) error {
	return errors.New("unexpected authorization challenge")
}

func TestWireToolRefusedBeforeSend(t *testing.T) {
	credentials := new(wireCredentials)
	session := connectWireMCP(t, wireMCPPeer{
		t: t, credentials: credentials,
		descriptor: `{"name":"probe","inputSchema":{"type":"object"}}`,
		call: func(json.RawMessage) string {
			t.Error("refused request reached server")
			return `{"resultType":"complete","content":[]}`
		},
	})
	tools, err := modeltest.Collect(scopemcp.DiscoverTools(t.Context(), []scopemcp.ToolSource{{Session: session}}, scopemcp.ToolDiscoveryConfig{}))
	if err != nil || len(tools) != 1 {
		t.Fatalf("discover tools: %v, %v", tools, err)
	}
	credentials.refusal = errors.New("private token source error")
	_, err = invokeTestTool(t.Context(), tools[0], "{}")
	failure, definite := tool.ClassifyFailure(err)
	if !definite || failure.Kind() != tool.FailureKindFailed || !errors.Is(failure.Cause(), credentials.refusal) {
		t.Fatalf("local refusal lost: %v", err)
	}
	text, ok := failure.Output().Text()
	if !ok || text == "" || strings.Contains(text, credentials.refusal.Error()) {
		t.Fatalf("unsafe failure output: %q", text)
	}
}

func TestWireContent(t *testing.T) {
	data, err := os.ReadFile("testdata/content.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name   string          `json:"name"`
		Result json.RawMessage `json:"result"`
		Valid  bool            `json:"valid"`
	}
	if err := jsonv2.Unmarshal(data, &cases, jsonv2.RejectUnknownMembers(true)); err != nil {
		t.Fatal(err)
	}
	for _, sample := range cases {
		t.Run(sample.Name, func(t *testing.T) {
			session := connectWireMCP(t, wireMCPPeer{t: t, descriptor: `{"name":"probe","inputSchema":{"type":"object"}}`, call: func(json.RawMessage) string { return string(sample.Result) }})
			tools, err := modeltest.Collect(scopemcp.DiscoverTools(t.Context(), []scopemcp.ToolSource{{Session: session}}, scopemcp.ToolDiscoveryConfig{}))
			if err != nil || len(tools) != 1 {
				t.Fatalf("discover tools: %v, %v", tools, err)
			}
			out, err := invokeTestTool(t.Context(), tools[0], "{}")
			if (err == nil) != sample.Valid {
				t.Fatalf("accepted=%t, want %t: %v", err == nil, sample.Valid, err)
			}
			if err == nil {
				encoded, err := scopemcp.EncodeToolResult(out)
				if err != nil || len(encoded.Content) != 1 {
					t.Fatalf("round trip: %v, %v", encoded, err)
				}
			}
		})
	}
}
