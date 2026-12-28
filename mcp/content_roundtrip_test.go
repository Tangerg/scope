package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	sdkmcp "github.com/Tangerg/go-sdk/mcp"

	"github.com/Tangerg/scope/core/content"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/jsonschema"
	"github.com/Tangerg/scope/mcp"
)

func connectContentServer(t *testing.T, server *sdkmcp.Server) *sdkmcp.ClientSession {
	t.Helper()
	serverTransport, clientTransport := sdkmcp.NewInMemoryTransports()
	serverSession, err := server.Connect(t.Context(), serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "content-test"}, nil)
	session, err := client.Connect(t.Context(), clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := errors.Join(session.Close(), serverSession.Close()); err != nil {
			t.Error(err)
		}
	})
	return session
}

func TestRemoteOutputSchemaAdmission(t *testing.T) {
	const objectSchema = `{"type":"object","properties":{"count":{"type":"integer"}},"required":["count"]}`
	for _, test := range []struct {
		name, schema, details string
		isError, invalid      bool
	}{
		{name: "valid", schema: objectSchema, details: `{"count":7}`},
		{name: "wrong type", schema: objectSchema, details: `{"count":"7"}`, invalid: true},
		{name: "missing property", schema: objectSchema, details: `{}`, invalid: true},
		{name: "missing content", schema: objectSchema, invalid: true},
		{name: "nullable null", schema: `{"type":["integer","null"]}`, details: `null`},
		{name: "array content", schema: `{"type":"array","items":{"type":"integer"}}`, details: `[1,2]`},
		{name: "boolean content", schema: `{"type":"boolean"}`, details: `false`},
		{name: "null is not absent", schema: `{"type":"null"}`, invalid: true},
		{name: "exact large integer", schema: `{"type":"integer"}`, details: `9007199254740993`},
		{name: "noninteger result", schema: `{"type":"integer"}`, details: `0.5`, invalid: true},
		{name: "schema absent", details: `"anything"`},
		{name: "failure has no success schema obligation", schema: objectSchema, details: `{"error":"failed"}`, isError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			descriptor := `{"name":"inspect","inputSchema":{"type":"object"}`
			if test.schema != "" {
				descriptor += `,"outputSchema":` + test.schema
			}
			descriptor += `}`
			session := connectWireMCP(t, wireMCPPeer{t: t, descriptor: descriptor, call: func(json.RawMessage) string {
				result := fmt.Sprintf(`{"resultType":"complete","content":[{"type":"text","text":"visible"}],"isError":%t`, test.isError)
				if test.details != "" {
					result += `,"structuredContent":` + test.details
				}
				return result + `}`
			}})
			remote := discoverTool(t, mcp.ToolSource{Session: session}, mcp.ToolDiscoveryConfig{})
			output, err := invokeTestTool(t.Context(), remote, `{}`)
			failure, definite := errors.AsType[*tool.Failure](err)
			if test.invalid {
				if err == nil || definite || len(output.Content) != 0 {
					t.Fatalf("call = %+v, %v, want a protocol error for an invalid success", output, err)
				}
				return
			}
			if definite != test.isError {
				t.Fatalf("call error = %v, want a definite failure: %t", err, test.isError)
			}
			if definite {
				output = failure.Output()
			} else if err != nil {
				t.Fatal(err)
			}
			if orderedStructuredContent(t, output.Details) != orderedStructuredContent(t, []byte(test.details)) {
				t.Fatalf("details = %s, want %s", output.Details, test.details)
			}
		})
	}
}

func TestTypedOutputSchemaSurvivesRegistrationAndDiscovery(t *testing.T) {
	type input struct {
		Value int `json:"value"`
	}
	type output struct {
		Doubled int `json:"doubled"`
	}
	executable, err := tool.NewFunc(tool.FuncConfig{Name: "double"},
		func(_ context.Context, arguments input) (output, error) {
			return output{Doubled: 2 * arguments.Value}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	binding, err := tool.Bind(executable)
	if err != nil {
		t.Fatal(err)
	}
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "typed-output"}, nil)
	if err = mcp.Register(server, binding); err != nil {
		t.Fatal(err)
	}
	session := connectContentServer(t, server)
	listed, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Tools) != 1 {
		t.Fatalf("listed %d tools, want 1", len(listed.Tools))
	}
	advertised, err := jsonv2.Marshal(listed.Tools[0].OutputSchema)
	if err != nil {
		t.Fatal(err)
	}
	want := orderedStructuredContent(t, binding.Contract().Definition().OutputSchema.JSON())
	if got := orderedStructuredContent(t, advertised); got != want {
		t.Fatalf("advertised output schema = %s, want %s", got, want)
	}
	remote := discoverTool(t, mcp.ToolSource{Session: session}, mcp.ToolDiscoveryConfig{})
	if got := orderedStructuredContent(t, remote.Definition().OutputSchema.JSON()); got != want {
		t.Fatalf("discovered output schema = %s, want %s", got, want)
	}
	result, err := invokeTestTool(t.Context(), remote, `{"value":21}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := orderedStructuredContent(t, result.Details); got != `{"doubled":42}` {
		t.Fatalf(`details = %s, want {"doubled":42}`, got)
	}
}

func TestMCPContentRoundTripThroughDiscoveryAndRegistration(t *testing.T) {
	annotations := &sdkmcp.Annotations{Audience: []sdkmcp.Role{"assistant"}, Priority: "0.750000000000000000001", LastModified: "2026-09-27T00:00:00Z"}
	meta := sdkmcp.Meta{"example/value": json.RawMessage(`{"id":9007199254740993,"fraction":0.12345678901234567890123456789,"nested":[18446744073709551615,null,{},[]]}`)}
	contents := []sdkmcp.Content{
		&sdkmcp.TextContent{Text: "visible text", Meta: meta, Annotations: annotations},
		&sdkmcp.ImageContent{Data: []byte{1, 2, 3}, MIMEType: "image/png", Meta: meta, Annotations: annotations},
		&sdkmcp.AudioContent{Data: []byte{4, 5}, MIMEType: "audio/mpeg", Meta: meta, Annotations: annotations},
		&sdkmcp.ResourceLink{URI: "https://example.com/report.pdf", Name: "report", MIMEType: "application/pdf", Title: "A report", Description: "Report description", Size: new(sdkmcp.ResourceSize(42)), Icons: []sdkmcp.Icon{{Source: "https://example.com/icon.png"}}, Meta: meta, Annotations: annotations},
		&sdkmcp.EmbeddedResource{Resource: &sdkmcp.ResourceContents{URI: "file:///repo/example.go", MIMEType: "text/plain", Text: "source body", Meta: meta}, Meta: meta, Annotations: annotations},
		&sdkmcp.EmbeddedResource{Resource: &sdkmcp.ResourceContents{URI: "file:///repo/image.png", MIMEType: "image/png", Blob: []byte{6, 7}, Meta: meta}, Meta: meta, Annotations: annotations},
		&sdkmcp.ResourceLink{URI: "https://example.com/photo.JPG", Name: "photo"},
		&sdkmcp.EmbeddedResource{Resource: &sdkmcp.ResourceContents{URI: "file:///repo/clip.wav", Blob: []byte{8}}},
	}
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "source"}, nil)
	server.AddTool(&sdkmcp.Tool{Name: "read", InputSchema: json.RawMessage(`{"type":"object"}`)}, func(context.Context, *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
		return &sdkmcp.CallToolResult{Content: contents}, nil
	})
	session := connectContentServer(t, server)
	remote := discoverTool(t, mcp.ToolSource{Session: session}, mcp.ToolDiscoveryConfig{})
	output, err := invokeTestTool(t.Context(), remote, `{}`)
	if err != nil {
		t.Fatal(err)
	}
	if source := output.Content[4]; source.Text != "source body" || !strings.Contains(string(source.Metadata.Raw(mcp.ContentMetadataKey)), "file:///repo/example.go") {
		t.Fatalf("embedded text = %+v, want its body and its URI", source)
	}
	for index, want := range []struct{ mime, envelope string }{
		{envelope: `{"type":"resource_link"}`},
		{envelope: `{"type":"resource","resource":{"uri":"file:///repo/clip.wav"}}`},
	} {
		part := output.Content[6+index]
		if envelope := string(part.Metadata.Raw(mcp.ContentMetadataKey)); part.Media.MIME != want.mime || envelope != want.envelope {
			t.Fatalf("content %d has MIME type %q and envelope %s, want %q and %s", 6+index, part.Media.MIME, envelope, want.mime, want.envelope)
		}
	}
	for index, native := range contents {
		messages, promptErr := mcp.PromptMessagesToChat([]*sdkmcp.PromptMessage{{Role: "user", Content: native}})
		if promptErr != nil {
			t.Fatal(promptErr)
		}
		if got, want := messages[0].Parts[0].Metadata, output.Content[index].Metadata; !reflect.DeepEqual(got, want) {
			t.Fatalf("prompt metadata of content %d = %v, want %v", index, got, want)
		}
	}
	proxy := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "proxy"}, nil)
	if err = registerTestTools(proxy, remote); err != nil {
		t.Fatal(err)
	}
	proxySession := connectContentServer(t, proxy)
	result, err := proxySession.CallTool(t.Context(), &sdkmcp.CallToolParams{Name: "read", Arguments: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	want, err := jsonv2.Marshal(contents)
	if err != nil {
		t.Fatal(err)
	}
	got, err := jsonv2.Marshal(result.Content)
	if err != nil {
		t.Fatal(err)
	}
	if orderedStructuredContent(t, got) != orderedStructuredContent(t, want) || !bytes.Contains(got, []byte(`"id":9007199254740993`)) {
		t.Fatalf("content after two servers = %s, want %s", got, want)
	}
}

func TestRetainedLinkSizeUsesTheProtocolIntegerContract(t *testing.T) {
	link, err := media.NewURI("text/plain", "urn:doc")
	if err != nil {
		t.Fatal(err)
	}
	link.Name = "doc"
	var values metadata.Map
	if err = values.Set(mcp.ContentMetadataKey, json.RawMessage(`{"type":"resource_link","size":9.007199254740993e15}`)); err != nil {
		t.Fatal(err)
	}
	output := tool.Output{Content: []content.Block{{Kind: content.Media, Media: link, Metadata: values}}}
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "retained-size"}, nil)
	if err = registerTestTools(server, contentOutputTool{output: output}); err != nil {
		t.Fatal(err)
	}
	session := connectContentServer(t, server)
	result, err := session.CallTool(t.Context(), &sdkmcp.CallToolParams{Name: "content", Arguments: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError || len(result.Content) != 1 {
		t.Fatalf("result = %+v, want one content item", result)
	}
	if size := result.Content[0].(*sdkmcp.ResourceLink).Size; size == nil || *size != 9007199254740993 {
		t.Fatalf("size = %v, want 9007199254740993", size)
	}
}

func TestCoreContentMetadataAndCitationsRoundTrip(t *testing.T) {
	var values metadata.Map
	if err := values.Set("app/value", json.RawMessage(`9007199254740993`)); err != nil {
		t.Fatal(err)
	}
	output := tool.Output{Content: []content.Block{{Kind: content.Text, Text: "evidence", Metadata: values,
		Citations: []content.Citation{{Source: content.CitationSource{Kind: content.CitationSourceURI, Value: "https://example.com/source"}, Title: "Source"}},
	}}}
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "core-source"}, nil)
	local := contentOutputTool{output: output}
	if err := registerTestTools(server, local); err != nil {
		t.Fatal(err)
	}
	session := connectContentServer(t, server)
	remote := discoverTool(t, mcp.ToolSource{Session: session}, mcp.ToolDiscoveryConfig{})
	got, err := invokeTestTool(t.Context(), remote, `{}`)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, output) {
		t.Fatalf("output = %+v, want %+v", got, output)
	}
}

func TestCoreMediaNamesRoundTrip(t *testing.T) {
	image, err := media.NewBytes("image/png", []byte{1})
	if err != nil {
		t.Fatal(err)
	}
	image.Name = "chart.png"
	audio, err := media.NewBytes("audio/mpeg", []byte{2})
	if err != nil {
		t.Fatal(err)
	}
	audio.Name = "voice.mp3"
	document, err := media.NewBytes("application/pdf", []byte{3})
	if err != nil {
		t.Fatal(err)
	}
	document.Name = "report.pdf"
	linked, err := media.NewURI("image/png", "https://example.com/a.png")
	if err != nil {
		t.Fatal(err)
	}
	linked.Name = "site"
	parts := []*media.Media{image, audio, document, linked}
	output := tool.Output{}
	for _, value := range parts {
		output.Content = append(output.Content, content.Block{Kind: content.Media, Media: value})
	}
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "named-media"}, nil)
	if err = registerTestTools(server, contentOutputTool{output: output}); err != nil {
		t.Fatal(err)
	}
	session := connectContentServer(t, server)

	result, err := session.CallTool(t.Context(), &sdkmcp.CallToolParams{Name: "content", Arguments: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	wire, err := jsonv2.Marshal(result.Content)
	if err != nil {
		t.Fatal(err)
	}
	want := `[
		{"type":"image","mimeType":"image/png","data":"AQ==","_meta":{"scope/content":{"name":"chart.png"}}},
		{"type":"audio","mimeType":"audio/mpeg","data":"Ag==","_meta":{"scope/content":{"name":"voice.mp3"}}},
		{"type":"resource","resource":{"uri":"scope://tool-output/report.pdf","mimeType":"application/pdf","blob":"Aw=="},"_meta":{"scope/content":{"name":"report.pdf"}}},
		{"type":"resource_link","uri":"https://example.com/a.png","name":"site","mimeType":"image/png"}
	]`
	if orderedStructuredContent(t, wire) != orderedStructuredContent(t, []byte(want)) {
		t.Fatalf("wire content = %s, want %s", wire, want)
	}

	remote := discoverTool(t, mcp.ToolSource{Session: session}, mcp.ToolDiscoveryConfig{})
	got, err := invokeTestTool(t.Context(), remote, `{}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Content) != len(parts) {
		t.Fatalf("got %d content blocks, want %d", len(got.Content), len(parts))
	}
	for index, want := range parts {
		if received := got.Content[index].Media; !reflect.DeepEqual(received, want) {
			t.Fatalf("media %d = %+v, want %+v", index, received, want)
		}
	}
}

func TestCoreMediaIdentityAndMetadataRoundTrip(t *testing.T) {
	var values metadata.Map
	if err := values.Set("source/page", json.RawMessage(`9007199254740993`)); err != nil {
		t.Fatal(err)
	}
	image, err := media.NewBytes("image/png", []byte{1})
	if err != nil {
		t.Fatal(err)
	}
	image.ID, image.Metadata = "image-1", values.Clone()
	document, err := media.NewBytes("application/pdf", []byte{3})
	if err != nil {
		t.Fatal(err)
	}
	document.ID, document.Name = "document-1", "report.pdf"
	linked, err := media.NewURI("image/png", "https://example.com/a.png")
	if err != nil {
		t.Fatal(err)
	}
	linked.ID, linked.Name, linked.Metadata = "link-1", "site", values.Clone()
	parts := []*media.Media{image, document, linked}
	output := tool.Output{}
	for _, value := range parts {
		output.Content = append(output.Content, content.Block{Kind: content.Media, Media: value})
	}
	failure, err := tool.NewFailure(tool.FailureConfig{Kind: tool.FailureKindFailed, Cause: errors.New("failed"), Output: output})
	if err != nil {
		t.Fatal(err)
	}

	for name, local := range map[string]tool.Tool{
		"success": contentOutputTool{output: output},
		"failure": contentOutputTool{err: failure},
	} {
		t.Run(name, func(t *testing.T) {
			server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "identified-media"}, nil)
			if err := registerTestTools(server, local); err != nil {
				t.Fatal(err)
			}
			session := connectContentServer(t, server)
			remote := discoverTool(t, mcp.ToolSource{Session: session}, mcp.ToolDiscoveryConfig{})
			got, err := invokeTestTool(t.Context(), remote, `{}`)
			if name == "failure" {
				received, found := errors.AsType[*tool.Failure](err)
				if !found {
					t.Fatalf("call error = %v, want a definite failure", err)
				}
				got, err = received.Output(), nil
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Content) != len(parts) {
				t.Fatalf("got %d content blocks, want %d", len(got.Content), len(parts))
			}
			for index, want := range parts {
				if received := got.Content[index].Media; !reflect.DeepEqual(received, want) {
					t.Fatalf("media %d = %+v, want %+v", index, received, want)
				}
			}

			if name != "success" {
				return
			}
			result, err := session.CallTool(t.Context(), &sdkmcp.CallToolParams{Name: "content", Arguments: json.RawMessage(`{}`)})
			if err != nil {
				t.Fatal(err)
			}
			messages := make([]*sdkmcp.PromptMessage, len(result.Content))
			for index, block := range result.Content {
				messages[index] = &sdkmcp.PromptMessage{Role: "user", Content: block}
			}
			prompt, err := mcp.PromptMessagesToChat(messages)
			if err != nil {
				t.Fatal(err)
			}
			if len(prompt) != len(parts) {
				t.Fatalf("got %d prompt messages, want %d", len(prompt), len(parts))
			}
			for index, want := range parts {
				if received := prompt[index].Parts[0].Media; !reflect.DeepEqual(received, want) {
					t.Fatalf("prompt media %d = %+v, want %+v", index, received, want)
				}
			}
		})
	}
}

func TestMediaReferencesDoNotCrossMCP(t *testing.T) {
	reference, err := media.NewReference("image/png", "file-opaque-1")
	if err != nil {
		t.Fatal(err)
	}
	output := tool.Output{Content: []content.Block{{Kind: content.Media, Media: reference}}}
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "reference-media"}, nil)
	if err = registerTestTools(server, contentOutputTool{output: output}); err != nil {
		t.Fatal(err)
	}
	session := connectContentServer(t, server)
	remote := discoverTool(t, mcp.ToolSource{Session: session}, mcp.ToolDiscoveryConfig{})
	if got, err := invokeTestTool(t.Context(), remote, `{}`); err == nil || len(got.Content) != 0 {
		t.Fatalf("call = %+v, %v, want an error for a provider reference", got, err)
	}
}

type contentOutputTool struct {
	output tool.Output
	err    error
}

func (c contentOutputTool) Definition() tool.Definition {
	return tool.Definition{Name: "content", InputSchema: jsonschema.MustParse(json.RawMessage(`{"type":"object"}`))}
}

func (c contentOutputTool) Call(context.Context, tool.Invocation) (tool.Result, error) {
	if c.err != nil {
		return tool.Result{}, c.err
	}
	return tool.Result{Output: c.output.Clone()}, nil
}
