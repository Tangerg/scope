package mcp

import (
	"errors"
	"reflect"
	"testing"

	sdkmcp "github.com/Tangerg/go-sdk/mcp"

	"github.com/Tangerg/scope/core/content"
	"github.com/Tangerg/scope/core/tool"
)

func TestRemoteResultContent(t *testing.T) {
	tests := []struct {
		name       string
		content    []sdkmcp.Content
		structured any
		wantText   string
		wantParts  int
		wantMedia  bool
	}{
		{name: "empty"},
		{name: "single text", content: []sdkmcp.Content{&sdkmcp.TextContent{Text: "hi"}}, wantText: "hi", wantParts: 1},
		{name: "structured fallback", structured: map[string]any{"answer": 42}, wantText: `{"answer":42}`},
		{
			name:       "content precedes structured fallback",
			content:    []sdkmcp.Content{&sdkmcp.TextContent{Text: "visible"}},
			structured: map[string]any{"answer": 42},
			wantText:   "visible",
			wantParts:  1,
		},
		{
			name: "multiple",
			content: []sdkmcp.Content{
				&sdkmcp.TextContent{Text: "a"},
				&sdkmcp.TextContent{Text: "b"},
			},
			wantText:  "ab",
			wantParts: 2,
		},
		{
			name:      "single non-text",
			content:   []sdkmcp.Content{&sdkmcp.ImageContent{MIMEType: "image/png", Data: []byte{1, 2, 3}}},
			wantParts: 1,
			wantMedia: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := (remoteResult{value: &sdkmcp.CallToolResult{
				Content:           test.content,
				StructuredContent: test.structured,
			}}).content()
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Content) != test.wantParts {
				t.Fatalf("got %d content blocks, want %d", len(got.Content), test.wantParts)
			}
			text, textOnly := got.Text()
			if textOnly == test.wantMedia || text != test.wantText {
				t.Errorf("Text() = %q, %t, want %q, %t", text, textOnly, test.wantText, !test.wantMedia)
			}
			if test.wantMedia && got.Content[0].Kind != content.Media {
				t.Errorf("kind = %q, want %q", got.Content[0].Kind, content.Media)
			}
		})
	}
}

func TestRemoteFailureRetainsMediaAndStructuredDetails(t *testing.T) {
	result := remoteResult{remoteName: "inspect", value: &sdkmcp.CallToolResult{
		IsError: true,
		Content: []sdkmcp.Content{
			&sdkmcp.TextContent{Text: "bad image"},
			&sdkmcp.ImageContent{MIMEType: "image/png", Data: []byte{1, 2, 3}},
		},
		StructuredContent: map[string]any{"code": "invalid"},
	}}
	want, err := result.content()
	if err != nil {
		t.Fatal(err)
	}
	_, err = result.unwrap()
	failure, definite := errors.AsType[*tool.Failure](err)
	if !definite {
		t.Fatalf("unwrap error = %v, want a definite failure", err)
	}
	if got := failure.Output(); !reflect.DeepEqual(got, want) {
		t.Errorf("failure output = %+v, want %+v", got, want)
	}
}
