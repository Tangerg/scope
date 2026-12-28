package mistral

import (
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/content"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/tool"
)

func TestToolOutputRejectsMediaInsteadOfDroppingIt(t *testing.T) {
	image, err := media.NewBytes("image/png", []byte("image"))
	if err != nil {
		t.Fatal(err)
	}
	message := chat.NewToolMessage(chat.ToolResult{
		ID: "call", Name: "inspect", Output: tool.Output{Content: []content.Block{{Kind: content.Media, Media: image}}},
	})
	if mapped, err := mapChatRequestMessages([]chat.Message{message}); err == nil {
		t.Fatalf("mapChatRequestMessages() = %+v, want an error", mapped)
	}
}
