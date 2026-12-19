package mcp_test

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"testing"

	"github.com/Tangerg/scope/jsonschema"

	sdkmcp "github.com/Tangerg/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	corecontent "github.com/Tangerg/scope/core/content"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/tool"
	scopemcp "github.com/Tangerg/scope/mcp"
)

func connectContentServer(t *testing.T, server *sdkmcp.Server) *sdkmcp.ClientSession {
	t.Helper()
	serverTransport, clientTransport := sdkmcp.NewInMemoryTransports()
	serverSession, err := server.Connect(t.Context(), serverTransport, nil)
	require.NoError(t, err)
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "content-test"}, nil)
	session, err := client.Connect(t.Context(), clientTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, session.Close())
		require.NoError(t, serverSession.Close())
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
			tools, err := modeltest.Collect(scopemcp.DiscoverTools(t.Context(), []scopemcp.ToolSource{{Session: session}}, scopemcp.ToolDiscoveryConfig{}))
			require.NoError(t, err)
			output, err := invokeTestTool(t.Context(), tools[0], `{}`)
			if test.invalid {
				require.Error(t, err)
				require.Empty(t, output.Content)
				_, failure := errors.AsType[*tool.Failure](err)
				require.False(t, failure, "invalid success is a protocol error, not a definite Tool failure")
				return
			}
			if test.isError {
				failure, found := errors.AsType[*tool.Failure](err)
				require.True(t, found)
				output = failure.Output()
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, orderedStructuredContent(t, []byte(test.details)), orderedStructuredContent(t, output.Details))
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
	require.NoError(t, err)
	binding, err := tool.Bind(executable)
	require.NoError(t, err)
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "typed-output"}, nil)
	require.NoError(t, scopemcp.Register(server, binding))
	session := connectContentServer(t, server)
	listed, err := session.ListTools(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, listed.Tools, 1)
	advertised, err := jsonv2.Marshal(listed.Tools[0].OutputSchema)
	require.NoError(t, err)
	require.JSONEq(t, string(binding.Contract().Definition().OutputSchema.JSON()), string(advertised))
	discovered, err := modeltest.Collect(scopemcp.DiscoverTools(t.Context(), []scopemcp.ToolSource{{Session: session}}, scopemcp.ToolDiscoveryConfig{}))
	require.NoError(t, err)
	require.Len(t, discovered, 1)
	require.JSONEq(t, string(advertised), string(discovered[0].Definition().OutputSchema.JSON()))
	result, err := invokeTestTool(t.Context(), discovered[0], `{"value":21}`)
	require.NoError(t, err)
	require.JSONEq(t, `{"doubled":42}`, string(result.Details))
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
	tools, err := modeltest.Collect(scopemcp.DiscoverTools(t.Context(), []scopemcp.ToolSource{{Session: session}}, scopemcp.ToolDiscoveryConfig{}))
	require.NoError(t, err)
	output, err := invokeTestTool(t.Context(), tools[0], `{}`)
	require.NoError(t, err)
	require.Equal(t, "source body", output.Content[4].Text)
	require.Contains(t, string(output.Content[4].Metadata.Raw(scopemcp.ContentMetadataKey)), "file:///repo/example.go")
	for index, want := range []struct{ mime, envelope string }{
		{envelope: `{"type":"resource_link"}`},
		{envelope: `{"type":"resource","resource":{"uri":"file:///repo/clip.wav"}}`},
	} {
		part := output.Content[6+index]
		require.Equal(t, want.mime, part.Media.MIME)
		require.Equal(t, want.envelope, string(part.Metadata.Raw(scopemcp.ContentMetadataKey)))
	}
	for index, content := range contents {
		messages, promptErr := scopemcp.PromptMessagesToChat([]*sdkmcp.PromptMessage{{Role: "user", Content: content}})
		require.NoError(t, promptErr)
		require.Equal(t, output.Content[index].Metadata, messages[0].Parts[0].Metadata)
	}
	proxy := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "proxy"}, nil)
	require.NoError(t, registerTestTools(proxy, tools[0]))
	proxySession := connectContentServer(t, proxy)
	result, err := proxySession.CallTool(t.Context(), &sdkmcp.CallToolParams{Name: "read", Arguments: json.RawMessage(`{}`)})
	require.NoError(t, err)
	want, err := jsonv2.Marshal(contents)
	require.NoError(t, err)
	got, err := jsonv2.Marshal(result.Content)
	require.NoError(t, err)
	require.Equal(t, orderedStructuredContent(t, want), orderedStructuredContent(t, got))
	require.Contains(t, string(got), `"id":9007199254740993`)
}

func TestRetainedLinkSizeUsesTheProtocolIntegerContract(t *testing.T) {
	link, err := media.NewURI("text/plain", "urn:doc")
	require.NoError(t, err)
	link.Name = "doc"
	var values metadata.Map
	require.NoError(t, values.Set(scopemcp.ContentMetadataKey, json.RawMessage(`{"type":"resource_link","size":9.007199254740993e15}`)))
	output := tool.Output{Content: []corecontent.Block{{Kind: corecontent.Media, Media: link, Metadata: values}}}
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "retained-size"}, nil)
	require.NoError(t, registerTestTools(server, contentOutputTool{output: output}))
	session := connectContentServer(t, server)
	result, err := session.CallTool(t.Context(), &sdkmcp.CallToolParams{Name: "content", Arguments: json.RawMessage(`{}`)})
	require.NoError(t, err)
	require.False(t, result.IsError)
	require.Len(t, result.Content, 1)
	require.Equal(t, new(sdkmcp.ResourceSize(9007199254740993)), result.Content[0].(*sdkmcp.ResourceLink).Size)
}

func TestCoreContentMetadataAndCitationsRoundTrip(t *testing.T) {
	var values metadata.Map
	require.NoError(t, values.Set("app/value", json.RawMessage(`9007199254740993`)))
	output := tool.Output{Content: []corecontent.Block{{Kind: corecontent.Text, Text: "evidence", Metadata: values,
		Citations: []corecontent.Citation{{Source: corecontent.CitationSource{Kind: corecontent.CitationSourceURI, Value: "https://example.com/source"}, Title: "Source"}},
	}}}
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "core-source"}, nil)
	local := contentOutputTool{output: output}
	require.NoError(t, registerTestTools(server, local))
	session := connectContentServer(t, server)
	tools, err := modeltest.Collect(scopemcp.DiscoverTools(t.Context(), []scopemcp.ToolSource{{Session: session}}, scopemcp.ToolDiscoveryConfig{}))
	require.NoError(t, err)
	got, err := invokeTestTool(t.Context(), tools[0], `{}`)
	require.NoError(t, err)
	require.Equal(t, output, got)
}

func TestCoreMediaNamesRoundTrip(t *testing.T) {
	image, err := media.NewBytes("image/png", []byte{1})
	require.NoError(t, err)
	image.Name = "chart.png"
	audio, err := media.NewBytes("audio/mpeg", []byte{2})
	require.NoError(t, err)
	audio.Name = "voice.mp3"
	document, err := media.NewBytes("application/pdf", []byte{3})
	require.NoError(t, err)
	document.Name = "report.pdf"
	linked, err := media.NewURI("image/png", "https://example.com/a.png")
	require.NoError(t, err)
	linked.Name = "site"
	parts := []*media.Media{image, audio, document, linked}
	output := tool.Output{}
	for _, value := range parts {
		output.Content = append(output.Content, corecontent.Block{Kind: corecontent.Media, Media: value})
	}
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "named-media"}, nil)
	require.NoError(t, registerTestTools(server, contentOutputTool{output: output}))
	session := connectContentServer(t, server)

	result, err := session.CallTool(t.Context(), &sdkmcp.CallToolParams{Name: "content", Arguments: json.RawMessage(`{}`)})
	require.NoError(t, err)
	wire, err := jsonv2.Marshal(result.Content)
	require.NoError(t, err)
	require.JSONEq(t, `[
		{"type":"image","mimeType":"image/png","data":"AQ==","_meta":{"scope/content":{"name":"chart.png"}}},
		{"type":"audio","mimeType":"audio/mpeg","data":"Ag==","_meta":{"scope/content":{"name":"voice.mp3"}}},
		{"type":"resource","resource":{"uri":"scope://tool-output/report.pdf","mimeType":"application/pdf","blob":"Aw=="},"_meta":{"scope/content":{"name":"report.pdf"}}},
		{"type":"resource_link","uri":"https://example.com/a.png","name":"site","mimeType":"image/png"}
	]`, string(wire))

	tools, err := modeltest.Collect(scopemcp.DiscoverTools(t.Context(), []scopemcp.ToolSource{{Session: session}}, scopemcp.ToolDiscoveryConfig{}))
	require.NoError(t, err)
	got, err := invokeTestTool(t.Context(), tools[0], `{}`)
	require.NoError(t, err)
	require.Len(t, got.Content, len(parts))
	for index, value := range parts {
		require.Equal(t, value, got.Content[index].Media)
	}
}

func TestCoreMediaIdentityAndMetadataRoundTrip(t *testing.T) {
	var values metadata.Map
	require.NoError(t, values.Set("source/page", json.RawMessage(`9007199254740993`)))
	image, err := media.NewBytes("image/png", []byte{1})
	require.NoError(t, err)
	image.ID, image.Metadata = "image-1", values.Clone()
	document, err := media.NewBytes("application/pdf", []byte{3})
	require.NoError(t, err)
	document.ID, document.Name = "document-1", "report.pdf"
	linked, err := media.NewURI("image/png", "https://example.com/a.png")
	require.NoError(t, err)
	linked.ID, linked.Name, linked.Metadata = "link-1", "site", values.Clone()
	parts := []*media.Media{image, document, linked}
	output := tool.Output{}
	for _, value := range parts {
		output.Content = append(output.Content, corecontent.Block{Kind: corecontent.Media, Media: value})
	}
	failure, err := tool.NewFailure(tool.FailureConfig{Kind: tool.FailureKindFailed, Cause: errors.New("failed"), Output: output})
	require.NoError(t, err)

	for name, local := range map[string]tool.Tool{
		"success": contentOutputTool{output: output},
		"failure": contentOutputTool{err: failure},
	} {
		t.Run(name, func(t *testing.T) {
			server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "identified-media"}, nil)
			require.NoError(t, registerTestTools(server, local))
			session := connectContentServer(t, server)
			tools, err := modeltest.Collect(scopemcp.DiscoverTools(t.Context(), []scopemcp.ToolSource{{Session: session}}, scopemcp.ToolDiscoveryConfig{}))
			require.NoError(t, err)
			got, err := invokeTestTool(t.Context(), tools[0], `{}`)
			if name == "failure" {
				remote, found := errors.AsType[*tool.Failure](err)
				require.True(t, found, "error = %v", err)
				got, err = remote.Output(), nil
			}
			require.NoError(t, err)
			require.Len(t, got.Content, len(parts))
			for index, value := range parts {
				require.Equal(t, value, got.Content[index].Media)
			}

			if name != "success" {
				return
			}
			result, err := session.CallTool(t.Context(), &sdkmcp.CallToolParams{Name: "content", Arguments: json.RawMessage(`{}`)})
			require.NoError(t, err)
			messages := make([]*sdkmcp.PromptMessage, len(result.Content))
			for index, content := range result.Content {
				messages[index] = &sdkmcp.PromptMessage{Role: "user", Content: content}
			}
			prompt, err := scopemcp.PromptMessagesToChat(messages)
			require.NoError(t, err)
			require.Len(t, prompt, len(parts))
			for index, value := range parts {
				require.Equal(t, value, prompt[index].Parts[0].Media)
			}
		})
	}
}

func TestMediaReferencesDoNotCrossMCP(t *testing.T) {
	reference, err := media.NewReference("image/png", "file-opaque-1")
	require.NoError(t, err)
	output := tool.Output{Content: []corecontent.Block{{Kind: corecontent.Media, Media: reference}}}
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "reference-media"}, nil)
	require.NoError(t, registerTestTools(server, contentOutputTool{output: output}))
	session := connectContentServer(t, server)
	tools, err := modeltest.Collect(scopemcp.DiscoverTools(t.Context(), []scopemcp.ToolSource{{Session: session}}, scopemcp.ToolDiscoveryConfig{}))
	require.NoError(t, err)
	got, err := invokeTestTool(t.Context(), tools[0], `{}`)
	require.Error(t, err)
	require.Empty(t, got.Content)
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
