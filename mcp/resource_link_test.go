package mcp_test

import (
	"bytes"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	sdkmcp "github.com/Tangerg/go-sdk/mcp"

	"github.com/Tangerg/scope/core/content"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/mcp"
)

func TestResourceLinkWirePreservesRequiredNameAndOptionalFields(t *testing.T) {
	for _, name := range []string{"", "report"} {
		t.Run(fmt.Sprintf("name=%q", name), func(t *testing.T) {
			linked, err := media.NewURI("application/pdf", "https://example.com/report.pdf")
			if err != nil {
				t.Fatal(err)
			}
			linked.Name = name
			var values metadata.Map
			if err = values.Set(mcp.ContentMetadataKey, json.RawMessage(`{
				"type":"resource_link","title":"A report","description":"Evidence","size":0,
				"icons":[{"src":"https://example.com/icon.png"}],
				"annotations":{"audience":["assistant"],"priority":0.75,"lastModified":"2026-09-27T00:00:00Z"},
				"_meta":{"record":9007199254740993}
			}`)); err != nil {
				t.Fatal(err)
			}
			output := tool.Output{Content: []content.Block{{Kind: content.Media, Media: linked, Metadata: values}}}
			server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "resource-link"}, nil)
			if err = registerTestTools(server, contentOutputTool{output: output}); err != nil {
				t.Fatal(err)
			}
			transport := httptest.NewServer(sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return server }, &sdkmcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
			t.Cleanup(transport.Close)
			body := fmt.Sprintf(`{"jsonrpc":"2.0","id":"call","method":"tools/call","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":%q,"io.modelcontextprotocol/clientCapabilities":{}},"name":"content","arguments":{}}}`, wireMCPVersion)
			request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, transport.URL, bytes.NewBufferString(body))
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Accept", "application/json, text/event-stream")
			request.Header.Set("Mcp-Protocol-Version", wireMCPVersion)
			request.Header.Set("Mcp-Method", "tools/call")
			request.Header.Set("Mcp-Name", "content")
			response, err := transport.Client().Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			if response.StatusCode != http.StatusOK {
				t.Fatalf("status = %s, want %d", response.Status, http.StatusOK)
			}
			var envelope struct {
				Result struct {
					Content []json.RawMessage `json:"content"`
				} `json:"result"`
				Error json.RawMessage `json:"error"`
			}
			if err = jsonv2.UnmarshalRead(response.Body, &envelope); err != nil {
				t.Fatal(err)
			}
			if len(envelope.Error) != 0 || len(envelope.Result.Content) != 1 {
				t.Fatalf("response has error %s and %d content items, want one item", envelope.Error, len(envelope.Result.Content))
			}
			want := fmt.Sprintf(`{
				"type":"resource_link","uri":"https://example.com/report.pdf","name":%q,
				"mimeType":"application/pdf","title":"A report","description":"Evidence","size":0,
				"icons":[{"src":"https://example.com/icon.png"}],
				"annotations":{"audience":["assistant"],"priority":0.75,"lastModified":"2026-09-27T00:00:00Z"},
				"_meta":{"record":9007199254740993}
			}`, name)
			if got := envelope.Result.Content[0]; orderedStructuredContent(t, got) != orderedStructuredContent(t, []byte(want)) {
				t.Fatalf("resource link = %s, want %s", got, want)
			}
		})
	}
}

func TestResourceLinkCanBeMappedBeforeTransportEncoding(t *testing.T) {
	linked, err := media.NewURI("application/pdf", "https://example.com/report.pdf")
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := mcp.EncodeToolResult(tool.Output{Content: []content.Block{{Kind: content.Media, Media: linked}}})
	if err != nil {
		t.Fatal(err)
	}
	converted, err := mcp.PromptMessagesToChat([]*sdkmcp.PromptMessage{{Role: "user", Content: encoded.Content[0]}})
	if err != nil {
		t.Fatal(err)
	}
	if len(converted) != 1 {
		t.Fatalf("converted %d messages, want 1", len(converted))
	}
	if got := converted[0].Parts[0].Media; !reflect.DeepEqual(got, linked) {
		t.Fatalf("converted media = %+v, want %+v", got, linked)
	}
}
