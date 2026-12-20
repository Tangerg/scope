package core_test

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"testing"
	"testing/iotest"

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

func TestProtocolDecodingScopesCallbacksAndStrictnessToOneValue(t *testing.T) {
	type envelope struct {
		Metadata chat.ResponseMetadata `json:"metadata"`
		Counter  int64                 `json:"counter"`
	}
	rewrite := jsonv2.WithUnmarshalers(jsonv2.UnmarshalFunc(func(_ []byte, target *int64) error {
		*target = 99
		return nil
	}))
	options := jsonv2.JoinOptions(rewrite, jsonv2.StringifyNumbers(true), jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true), jsonv2.MatchCaseInsensitiveNames(true))
	var result envelope
	raw := []byte(`{"metadata":{"usage":{"output_tokens":42}},"counter":"7"}`)
	if err := jsonv2.Unmarshal(raw, &result, options); err != nil || result.Metadata.Usage == nil || result.Metadata.Usage.OutputTokens != 42 || result.Counter != 99 {
		t.Fatalf("options escaped their scope: %+v, %v", result, err)
	}
	prior := result.Metadata.Usage
	for _, invalid := range []string{
		`{"usage":{"output_tokens":1,"output_tokens":2}}`,
		`{"usage":{"OUTPUT_TOKENS":42}}`,
		`{"usage":{"output_tokens":"42"}}`,
		"{\"id\":\"broken\xff\"}",
	} {
		if err := jsonv2.Unmarshal([]byte(invalid), &result.Metadata, options); err == nil || result.Metadata.Usage != prior || prior.OutputTokens != 42 {
			t.Fatalf("accepted %q or mutated previous value: %+v, %v", invalid, result, err)
		}
	}
}

func TestProtocolDecodingConsumesOneValueAndOwnsItsMetadata(t *testing.T) {
	stream := []byte(`{"text":"one","metadata":{"exact":9007199254740993}}
 {"text":"two","metadata":{}}
 {"text":"three","metadata":{"invalid":1,"invalid":2}}`)
	decoder := jsontext.NewDecoder(iotest.OneByteReader(bytes.NewReader(stream)))
	var first, second document.Document
	if err := jsonv2.UnmarshalDecode(decoder, &first); err != nil {
		t.Fatal(err)
	}
	if err := jsonv2.UnmarshalDecode(decoder, &second); err != nil {
		t.Fatal(err)
	}
	if err := jsonv2.UnmarshalDecode(decoder, &second); err == nil {
		t.Fatal("accepted duplicate field")
	}
	clear(stream)
	if first.Text != "one" || string(first.Metadata.Raw("exact")) != "9007199254740993" || second.Text != "two" || second.Metadata.IsZero() || second.Metadata.Len() != 0 {
		t.Fatalf("stream changed an admitted value: %+v, %+v", first, second)
	}
}

func TestProtocolEncodingProtectsRequiredZeroesAndExactNumbers(t *testing.T) {
	type envelope struct {
		Tokens  *embedding.Usage    `json:"tokens"`
		Safety  *moderation.Verdict `json:"safety"`
		Offset  document.ByteRange  `json:"offset"`
		Facts   metadata.Map        `json:"facts"`
		Outside int64               `json:"outside"`
	}
	value := envelope{Tokens: new(embedding.Usage), Safety: new(moderation.Verdict), Offset: document.ByteRange{End: 1}}
	const numbers = `[9007199254740993,1e1000,-0,0.1000000000000000001]`
	if err := value.Facts.Set("numbers", json.RawMessage(numbers)); err != nil {
		t.Fatal(err)
	}
	data, err := jsonv2.Marshal(value, jsonv2.OmitZeroStructFields(true), jsontext.CanonicalizeRawInts(true), jsontext.CanonicalizeRawFloats(true))
	if err != nil {
		t.Fatal(err)
	}
	var decoded envelope
	if err := jsonv2.Unmarshal(data, &decoded); err != nil || decoded.Tokens == nil || decoded.Safety == nil || decoded.Offset != value.Offset {
		t.Errorf("unreadable protocol %s: %v", data, err)
	}
	if !bytes.Contains(data, []byte(numbers)) || bytes.Contains(data, []byte("outside")) {
		t.Errorf("changed numbers or caller settings: %s", data)
	}
}

func TestProtocolOptionsDistinguishDefaultsFromNull(t *testing.T) {
	t.Run("chat", checkOptions[chat.Options])
	t.Run("decision", checkOptions[decision.Options])
	t.Run("embedding", checkOptions[embedding.Options])
	t.Run("image", checkOptions[image.Options])
	t.Run("moderation", checkOptions[moderation.Options])
	t.Run("rerank", checkOptions[rerank.Options])
	t.Run("speech", checkOptions[speech.Options])
	t.Run("transcription", checkOptions[transcription.Options])
	t.Run("search", checkOptions[vectorstore.SearchOptions])
}

func checkOptions[T any](t *testing.T) {
	schema, err := jsonschema.For[T]()
	if err != nil {
		t.Fatal(err)
	}
	var options T
	if err = jsonv2.Unmarshal([]byte(`{}`), &options); err != nil {
		t.Fatal(err)
	}
	wire, err := jsonv2.Marshal(options)
	if err != nil || string(wire) != "{}" {
		t.Fatalf("default overrides = %s, %v", wire, err)
	}
	if err = schema.Validate(wire); err != nil {
		t.Fatalf("schema requires an override: %v", err)
	}
	if err = jsonv2.Unmarshal([]byte(`null`), &options); err == nil {
		t.Fatal("null supplied an implicit set of defaults")
	}
	if err = schema.Validate([]byte(`null`)); !errors.Is(err, jsonschema.ErrValidation) {
		t.Fatalf("null options passed schema admission: %v", err)
	}
}

func TestProtocolScoreBoundsAgreeWithSchema(t *testing.T) {
	t.Run("probability", checkUnitInterval[decision.Probability])
	t.Run("relevance", checkUnitInterval[vectorstore.Score])
}

func checkUnitInterval[T ~float64](t *testing.T) {
	schema, err := jsonschema.For[T]()
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		input string
		valid bool
	}{
		{`0`, true}, {`1`, true}, {`0.25`, true},
		{`-0.01`, false}, {`1.01`, false}, {`null`, false},
	} {
		value := T(0.75)
		decodeErr := jsonv2.Unmarshal([]byte(test.input), &value)
		schemaErr := schema.Validate([]byte(test.input))
		if (decodeErr == nil) != test.valid || (schemaErr == nil) != test.valid {
			t.Errorf("%s: decode %v, schema %v", test.input, decodeErr, schemaErr)
		}
		if !test.valid && value != 0.75 {
			t.Errorf("invalid %s changed the previous score", test.input)
		}
	}
}
