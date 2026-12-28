package bedrock

import (
	"encoding/json"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"

	"github.com/Tangerg/scope/core/content"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/tool"
)

func TestToolResultContentPreservesJSONTextAndMedia(t *testing.T) {
	structured, err := mapToolResultContent(tool.Output{Details: json.RawMessage(`{"count":2}`)})
	if err != nil {
		t.Fatal(err)
	}
	if len(structured) != 1 {
		t.Fatalf("structured content = %#v", structured)
	}
	if _, ok := structured[0].(*types.ToolResultContentBlockMemberJson); !ok {
		t.Fatalf("structured block = %#v", structured[0])
	}

	image, err := media.NewBytes("image/png", []byte("image"))
	if err != nil {
		t.Fatal(err)
	}
	document, err := media.NewBytes("application/pdf", []byte("pdf"))
	if err != nil {
		t.Fatal(err)
	}
	document.Name = "evidence.pdf"
	blocks, err := mapToolResultContent(tool.Output{Content: []content.Block{
		{Kind: content.Text, Text: "summary"}, {Kind: content.Media, Media: image}, {Kind: content.Media, Media: document},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 3 {
		t.Fatalf("content = %#v", blocks)
	}
	if _, ok := blocks[0].(*types.ToolResultContentBlockMemberText); !ok {
		t.Fatalf("text block = %#v", blocks[0])
	}
	if _, ok := blocks[1].(*types.ToolResultContentBlockMemberImage); !ok {
		t.Fatalf("image block = %#v", blocks[1])
	}
	if _, ok := blocks[2].(*types.ToolResultContentBlockMemberDocument); !ok {
		t.Fatalf("document block = %#v", blocks[2])
	}
}

func TestToolResultContentRejectsUnsupportedAudio(t *testing.T) {
	audio, err := media.NewBytes("audio/wav", []byte("audio"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = mapToolResultContent(tool.Output{Content: []content.Block{{Kind: content.Media, Media: audio}}})
	if err == nil {
		t.Fatal("mapToolResultContent accepted audio")
	}
}
