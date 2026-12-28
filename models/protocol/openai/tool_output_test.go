package openai

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/content"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/tool"
)

func TestResponsesToolOutputPreservesStructuredAndMultimodalContent(t *testing.T) {
	structured, err := mapResponsesToolOutput(tool.Output{Details: json.RawMessage(`{"count":2}`)})
	if err != nil {
		t.Fatal(err)
	}
	if !structured.OfString.Valid() || structured.OfString.Value != `{"count":2}` {
		t.Fatalf("structured output = %#v", structured)
	}

	image, err := media.NewBytes("image/png", []byte("image"))
	if err != nil {
		t.Fatal(err)
	}
	file, err := media.NewReference("application/pdf", "file-id")
	if err != nil {
		t.Fatal(err)
	}
	file.Name = "evidence.pdf"
	mapped, err := mapResponsesToolOutput(tool.Output{Content: []content.Block{
		{Kind: content.Text, Text: "summary"}, {Kind: content.Media, Media: image}, {Kind: content.Media, Media: file},
	}})
	if err != nil {
		t.Fatal(err)
	}
	items := mapped.OfResponseFunctionCallOutputItemArray
	if len(items) != 3 || items[0].OfInputText == nil || items[1].OfInputImage == nil || items[2].OfInputFile == nil {
		t.Fatalf("mapped output = %#v", mapped)
	}
	mappedImage := items[1].OfInputImage
	if mappedImage.FileID.Valid() || !mappedImage.ImageURL.Valid() || !strings.HasPrefix(mappedImage.ImageURL.Value, "data:image/png;base64,") {
		t.Fatalf("mapped image = %#v", mappedImage)
	}
	mappedFile := items[2].OfInputFile
	if !mappedFile.FileID.Valid() || mappedFile.FileID.Value != "file-id" || mappedFile.FileURL.Valid() || mappedFile.FileData.Valid() {
		t.Fatalf("mapped file = %#v", mappedFile)
	}
}

func TestOpenAIChatToolOutputRejectsMediaInsteadOfDroppingIt(t *testing.T) {
	image, err := media.NewBytes("image/png", []byte("image"))
	if err != nil {
		t.Fatal(err)
	}
	message := chat.NewToolMessage(chat.ToolResult{
		ID: "call", Name: "inspect", Output: tool.Output{Content: []content.Block{{Kind: content.Media, Media: image}}},
	})
	if _, err := mapRequestMessage(message); err == nil || !strings.Contains(err.Error(), "does not support media Tool output") {
		t.Fatalf("mapRequestMessage error = %v", err)
	}
}

func TestFlaglessToolResultsCarryTheErrorFlagInBand(t *testing.T) {
	failed := chat.ToolResult{ID: "call", Name: "inspect", Output: tool.NewTextOutput("file not found"), IsError: true}
	mapped, err := mapRequestMessage(chat.NewToolMessage(failed))
	if err != nil {
		t.Fatal(err)
	}
	if len(mapped) != 1 || mapped[0].OfTool == nil || mapped[0].OfTool.Content.OfString.Value != "error: file not found" {
		t.Fatalf("chat completions tool message = %#v", mapped)
	}
	items, err := mapResponsesToolResults(chat.NewToolMessage(failed).Parts, nil)
	if err != nil {
		t.Fatal(err)
	}
	output := items[0].OfFunctionCallOutput.Output.OfResponseFunctionCallOutputItemArray
	if len(output) != 2 || output[0].OfInputText == nil || output[0].OfInputText.Text != "error: " || output[1].OfInputText.Text != "file not found" {
		t.Fatalf("responses tool output = %#v", items)
	}
}
