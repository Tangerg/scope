package mistral_test

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/models/mistral"
)

func TestChatSendsEveryKindOfMediaByValueOrByURL(t *testing.T) {
	inline := func(mimeType string) *media.Media {
		value, err := media.NewBytes(mimeType, []byte("abc"))
		if err != nil {
			t.Fatal(err)
		}
		value.Name = "file"
		return value
	}
	linked := func(mimeType string) *media.Media {
		value, err := media.NewURI(mimeType, "https://files.example/input")
		if err != nil {
			t.Fatal(err)
		}
		value.Name = "file"
		return value
	}
	const slides = "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	for _, test := range []struct {
		name  string
		media *media.Media
		want  string
	}{
		{"inline image", inline("image/png"), `{"image_url":"data:image/png;base64,YWJj","type":"image_url"}`},
		{"linked image", linked("image/png"), `{"image_url":"https://files.example/input","type":"image_url"}`},
		{"inline document", inline("application/pdf"), `{"document_name":"file","document_url":"data:application/pdf;base64,YWJj","type":"document_url"}`},
		{"linked document", linked("application/pdf"), `{"document_name":"file","document_url":"https://files.example/input","type":"document_url"}`},
		{"slides", inline(slides), `{"document_name":"file","document_url":"data:` + slides + `;base64,YWJj","type":"document_url"}`},
		{"text", inline("text/markdown"), `{"document_name":"file","document_url":"data:text/markdown;base64,YWJj","type":"document_url"}`},
		{"inline audio", inline("audio/mpeg"), `{"input_audio":"YWJj","type":"input_audio"}`},
		{"linked audio", linked("audio/mpeg"), `{"input_audio":"https://files.example/input","type":"input_audio"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			var wire struct {
				Messages []struct {
					Content []jsontext.Value `json:"content"`
				} `json:"messages"`
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := jsonv2.UnmarshalRead(r.Body, &wire); err != nil {
					t.Error(err)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"id\":\"chat\",\"model\":\"mistral-small-latest\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			}))
			defer server.Close()
			model, err := mistral.NewChat(t.Context(), mistral.ChatConfig{APIKey: "test", BaseURL: server.URL, DefaultOptions: chat.Options{Model: mistral.ModelSmall}})
			if err != nil {
				t.Fatal(err)
			}
			request := &chat.Request{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("describe"), chat.NewMediaPart(test.media))}}
			if _, err := model.Call(t.Context(), request); err != nil {
				t.Fatal(err)
			}
			got := wire.Messages[0].Content[1]
			if err := got.Canonicalize(); err != nil || string(got) != test.want {
				t.Fatalf("chunk = %s, %v, want %s", got, err, test.want)
			}
		})
	}
}
