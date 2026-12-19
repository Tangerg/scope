package core_test

import (
	"bytes"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/image"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/metering"
	"github.com/Tangerg/scope/core/moderation"
	"github.com/Tangerg/scope/core/rerank"
	"github.com/Tangerg/scope/core/speech"
	toolcontract "github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/core/transcription"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/jsonschema"
)

func TestProtocolJSONRejectsUnknownMembersWithoutChangingReceiver(t *testing.T) {
	imageMedia, err := media.NewBytes("image/png", []byte{1})
	if err != nil {
		t.Fatal(err)
	}
	audioMedia, err := media.NewBytes("audio/wav", []byte{1})
	if err != nil {
		t.Fatal(err)
	}
	message := chat.NewAssistantMessage(chat.NewTextPart("answer"))
	for _, test := range []struct {
		name  string
		value any
	}{
		{"usage receipt", &metering.Receipt{ID: "one", Source: metering.Decision, Counts: metering.Counts{Output: metering.Reported(0)}}},
		{"chat request", &chat.Request{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("question"))}}},
		{"chat response", &chat.Response{Output: &chat.Output{Message: &message, FinishReason: chat.FinishReasonStop}}},
		{"chat delta", &chat.ResponseDelta{Parts: []chat.PartDelta{chat.NewTextDelta("answer")}}},
		{"chat options", &chat.Options{Model: "audit"}},
		{"chat output format", &chat.OutputFormat{Type: chat.OutputFormatText}},
		{"document", &document.Document{ID: "doc", Text: "evidence"}},
		{"media", imageMedia},
		{"embedding request", &embedding.Request{Texts: []string{"text"}}},
		{"embedding response", &embedding.Response{Outputs: []*embedding.Output{{Embedding: []float64{1}}}}},
		{"image request", &image.Request{Prompt: "image"}},
		{"image response", &image.Response{Outputs: []*image.Output{{Media: imageMedia}}}},
		{"moderation request", &moderation.Request{Texts: []string{"text"}}},
		{"moderation response", &moderation.Response{Outputs: []*moderation.Output{{Categories: moderation.Categories{"provider/category": {Score: 0.5}}}}}},
		{"rerank request", &rerank.Request{Query: "query", Documents: []string{"text"}}},
		{"rerank response", &rerank.Response{Results: []*rerank.Result{{Index: 0, Score: 0.5}}}},
		{"speech request", &speech.Request{Text: "text"}},
		{"speech response", &speech.Response{Output: &speech.Output{MIME: "audio/mpeg", Audio: []byte{1}}}},
		{"transcription request", &transcription.Request{Audio: audioMedia}},
		{"transcription response", &transcription.Response{Output: &transcription.Output{Text: "text"}}},
		{"vector batch", &vectorstore.Batch{Space: "fixture", Records: []vectorstore.Record{{Document: &document.Document{ID: "doc", Text: "text"}, Values: []float64{1}}}}},
		{"vector query", &vectorstore.Query{Space: "fixture", Values: []float64{1}}},
		{"search options", &vectorstore.SearchOptions{TopK: 1}},
	} {
		t.Run(test.name, func(t *testing.T) {
			before, marshalErr := jsonv2.Marshal(test.value)
			if marshalErr != nil {
				t.Fatal(marshalErr)
			}
			if decodeErr := jsonv2.Unmarshal(before, test.value); decodeErr != nil {
				t.Fatalf("valid round trip: %v", decodeErr)
			}
			unknown := []byte(string(before[:len(before)-1]) + `,"unexpected":true}`)
			if decodeErr := jsonv2.Unmarshal(unknown, test.value); !errors.Is(decodeErr, jsonv2.ErrUnknownName) {
				t.Fatalf("decode error = %v, want unknown object member", decodeErr)
			}
			after, marshalErr := jsonv2.Marshal(test.value)
			if marshalErr != nil || !bytes.Equal(before, after) {
				t.Fatalf("rejected decode changed receiver: before=%s after=%s error=%v", before, after, marshalErr)
			}
		})
	}
}

func TestProtocolJSONPreservesOpenPayloads(t *testing.T) {
	const opaque = `{"unexpected":{"large":9007199254740993,"nullable":null}}`
	var request chat.Request
	data := []byte(`{"messages":[{"role":"user","parts":[{"kind":"text","text":"question"}],"metadata":{"provider/fact":` + opaque + `}}],"options":{"extensions":{"provider/option":` + opaque + `}}}`)
	if err := jsonv2.Unmarshal(data, &request); err != nil {
		t.Fatal(err)
	}
	if got := string(request.Messages[0].Metadata.Raw("provider/fact")); got != opaque {
		t.Fatalf("metadata = %s, want %s", got, opaque)
	}
	extension, present, err := request.Options.Extensions.Decode[json.RawMessage]("provider/option")
	if err != nil || !present || string(extension) != opaque {
		t.Fatalf("extension = %s, %t, %v", extension, present, err)
	}
	var output toolcontract.Output
	if err := jsonv2.Unmarshal([]byte(`{"details":`+opaque+`}`), &output); err != nil {
		t.Fatal(err)
	}
	if got := string(output.Details); got != opaque {
		t.Fatalf("tool details = %s, want %s", got, opaque)
	}
}

func TestProtocolJSONPreservesExplicitEmptyValues(t *testing.T) {
	for _, test := range []struct {
		name   string
		value  any
		member string
		want   string
	}{
		{"empty schema", chat.OutputFormat{Type: chat.OutputFormatJSONSchema, Name: "answer", Schema: jsonschema.MustParse([]byte(`{}`))}, "schema", `{}`},
		{"empty stop override", chat.Options{Stop: []string{}}, "stop", `[]`},
		{"zero temperature override", chat.Options{Temperature: new(float64)}, "temperature", `0`},
		{"zero seed override", image.Options{Seed: new(int64)}, "seed", `0`},
		{"empty response metadata", chat.ResponseDelta{Parts: []chat.PartDelta{chat.NewTextDelta("text")}, Metadata: &chat.ResponseMetadata{}}, "metadata", `{}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			encoded, err := jsonv2.Marshal(test.value)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err := jsonv2.Unmarshal(encoded, &fields); err != nil {
				t.Fatal(err)
			}
			if string(fields[test.member]) != test.want {
				t.Fatalf("%s = %s, want %s in %s", test.member, fields[test.member], test.want, encoded)
			}
		})
	}
}

func TestProtocolMetadataRejectsNonObjects(t *testing.T) {
	for _, test := range []struct {
		receiver any
		member   string
		domain   error
	}{
		{new(chat.Message), "metadata", chat.ErrInvalidMessage},
		{new(chat.Part), "metadata", chat.ErrInvalidPart},
		{new(chat.ResponseMetadata), "extra", chat.ErrInvalidResponse},
		{new(decision.ResponseMetadata), "extra", decision.ErrInvalidResponse},
		{new(document.Document), "metadata", document.ErrInvalidDocument},
		{new(embedding.Output), "metadata", embedding.ErrInvalidResponse},
		{new(embedding.ResponseMetadata), "extra", embedding.ErrInvalidResponse},
		{new(image.Output), "metadata", image.ErrInvalidResponse},
		{new(image.ResponseMetadata), "extra", image.ErrInvalidResponse},
		{new(moderation.Output), "metadata", moderation.ErrInvalidResponse},
		{new(moderation.ResponseMetadata), "extra", moderation.ErrInvalidResponse},
		{new(rerank.ResponseMetadata), "extra", rerank.ErrInvalidResponse},
		{new(speech.Output), "metadata", speech.ErrInvalidResponse},
		{new(speech.ResponseMetadata), "extra", speech.ErrInvalidResponse},
		{new(transcription.Output), "metadata", transcription.ErrInvalidResponse},
		{new(transcription.ResponseMetadata), "extra", transcription.ErrInvalidResponse},
	} {
		data := []byte(`{"` + test.member + `":[]}`)
		err := jsonv2.Unmarshal(data, test.receiver)
		if !errors.Is(err, test.domain) || !errors.Is(err, metadata.ErrInvalidValue) {
			t.Errorf("%T decoding %s: %v, want %v and invalid metadata", test.receiver, data, err, test.domain)
		}
	}
}

func TestNewDocumentLeavesUnspecifiedMetadataAbsent(t *testing.T) {
	inline, err := media.NewBytes("image/png", []byte{1})
	if err != nil {
		t.Fatal(err)
	}
	doc, err := document.NewDocument("", inline)
	if err != nil {
		t.Fatal(err)
	}
	data, err := jsonv2.Marshal(doc)
	if err != nil || bytes.Contains(data, []byte(`"metadata"`)) {
		t.Fatalf("document or media has unrequested metadata: %s, %v", data, err)
	}
}
