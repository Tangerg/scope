package media_test

import (
	"bytes"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/jsonschema"
)

func TestNewBytesCopiesInputAndOutput(t *testing.T) {
	input := []byte("payload")
	m, err := media.NewBytes("application/octet-stream", input)
	if err != nil {
		t.Fatal(err)
	}
	input[0] = 'X'

	got, err := m.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	got[0] = 'Y'
	second, err := m.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if string(second) != "payload" {
		t.Fatalf("stored bytes = %q, want payload", second)
	}
}

func TestMediaClone(t *testing.T) {
	value, err := media.NewBytes("image/png", []byte("payload"))
	if err != nil {
		t.Fatal(err)
	}
	if err := value.Metadata.Set("source", "caller"); err != nil {
		t.Fatal(err)
	}

	clone := value.Clone()
	clone.Source.Bytes[0] = 'X'
	clone.Metadata["source"][1] = 'X'

	if got := string(value.Source.Bytes); got != "payload" {
		t.Fatalf("source bytes = %q, want payload", got)
	}
	if got := string(value.Metadata["source"]); got != `"caller"` {
		t.Fatalf("source metadata = %s, want caller", got)
	}

	var nilMedia *media.Media
	if nilMedia.Clone() != nil {
		t.Fatal("nil Media.Clone must return nil")
	}
}

func TestConstructorsRejectInvalidInputs(t *testing.T) {
	tests := []struct {
		name string
		new  func() (*media.Media, error)
		want error
	}{
		{name: "blank MIME", new: func() (*media.Media, error) { return media.NewBytes(" ", []byte("x")) }, want: media.ErrInvalidMIME},
		{name: "malformed MIME", new: func() (*media.Media, error) { return media.NewBytes("image", []byte("x")) }, want: media.ErrInvalidMIME},
		{name: "empty bytes", new: func() (*media.Media, error) { return media.NewBytes("image/png", nil) }, want: media.ErrInvalidSource},
		{name: "relative URI", new: func() (*media.Media, error) { return media.NewURI("image/png", "/image.png") }, want: media.ErrInvalidSource},
		{name: "empty URI resource", new: func() (*media.Media, error) { return media.NewURI("image/png", "https://") }, want: media.ErrInvalidSource},
		{name: "blank reference", new: func() (*media.Media, error) { return media.NewReference("image/png", "  ") }, want: media.ErrInvalidSource},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := tt.new()
			if !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want errors.Is(%v)", err, tt.want)
			}
		})
	}
}

func TestMediaSourceValidateRejectsAmbiguousAndUnknownSources(t *testing.T) {
	tests := []media.Source{
		{},
		{Kind: "future", Ref: "value"},
		{Kind: media.SourceBytes, Bytes: []byte("x"), URI: "https://example.com"},
		{Kind: media.SourceURI, URI: "https://example.com", Ref: "also-set"},
		{Kind: media.SourceReference, Bytes: []byte("x"), Ref: "ref"},
	}
	for _, source := range tests {
		if err := source.Validate(); !errors.Is(err, media.ErrInvalidSource) {
			t.Errorf("Validate(%+v) error = %v, want ErrInvalidSource", source, err)
		}
	}
}

func TestAccessorsRejectWrongKind(t *testing.T) {
	m, err := media.NewURI("image/png", "https://example.com/image.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Bytes(); !errors.Is(err, media.ErrInvalidSource) {
		t.Fatalf("Bytes error = %v, want ErrInvalidSource", err)
	}
	if got, err := m.URI(); err != nil || got != "https://example.com/image.png" {
		t.Fatalf("URI = (%q, %v)", got, err)
	}
	if _, err := m.Reference(); !errors.Is(err, media.ErrInvalidSource) {
		t.Fatalf("Reference error = %v, want ErrInvalidSource", err)
	}
}

func TestReferenceAccessor(t *testing.T) {
	m, err := media.NewReference("application/pdf", "file-123")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := m.Reference(); err != nil || got != "file-123" {
		t.Fatalf("Reference = (%q, %v)", got, err)
	}
}

func TestNilAccessors(t *testing.T) {
	var m *media.Media
	if _, err := m.Bytes(); !errors.Is(err, media.ErrNilMedia) {
		t.Fatalf("Bytes error = %v, want ErrNilMedia", err)
	}
	if _, err := m.URI(); !errors.Is(err, media.ErrNilMedia) {
		t.Fatalf("URI error = %v, want ErrNilMedia", err)
	}
	if _, err := m.Reference(); !errors.Is(err, media.ErrNilMedia) {
		t.Fatalf("Reference error = %v, want ErrNilMedia", err)
	}
	if err := m.Validate(); !errors.Is(err, media.ErrNilMedia) {
		t.Fatalf("Validate error = %v, want ErrNilMedia", err)
	}
}

func TestJSONRoundTrip(t *testing.T) {
	tests := []struct {
		name string
		new  func() (*media.Media, error)
	}{
		{name: "bytes", new: func() (*media.Media, error) { return media.NewBytes("image/png", []byte{1, 2, 3, 255}) }},
		{name: "URI", new: func() (*media.Media, error) { return media.NewURI("image/png", "data:image/png;base64,AQID") }},
		{name: "reference", new: func() (*media.Media, error) { return media.NewReference("image/png", "file-123") }},
		{name: "unknown MIME", new: func() (*media.Media, error) { return media.NewURI("", "https://example.com/image.png") }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src, err := tt.new()
			if err != nil {
				t.Fatal(err)
			}
			src.ID = "media-1"
			src.Name = "image.png"
			if setErr := src.Metadata.Set("width", 64); setErr != nil {
				t.Fatal(setErr)
			}

			encoded, err := jsonv2.Marshal(src)
			if err != nil {
				t.Fatalf("Marshal: %v", err)
			}
			if !strings.Contains(string(encoded), `"kind":"`+string(src.Source.Kind)+`"`) {
				t.Fatalf("missing source discriminator: %s", encoded)
			}

			var got media.Media
			if err := jsonv2.Unmarshal(encoded, &got); err != nil {
				t.Fatalf("Unmarshal: %v", err)
			}
			if got.MIME != src.MIME || got.ID != src.ID || got.Name != src.Name || got.Source.Kind != src.Source.Kind {
				t.Fatalf("round trip = %+v, want %+v", got, *src)
			}
			if !bytes.Equal(got.Source.Bytes, src.Source.Bytes) || got.Source.URI != src.Source.URI || got.Source.Ref != src.Source.Ref {
				t.Fatalf("round-trip source = %+v, want %+v", got.Source, src.Source)
			}
		})
	}
}

func TestJSONRejectsInvalidValues(t *testing.T) {
	tests := []string{
		`{"mime":"image/png","source":{"kind":"future","ref":"x"}}`,
		`{"mime":"image/png","source":{"kind":"bytes","bytes":"%%%"}}`,
		`{"mime":"image/png","source":{"kind":"uri","uri":"relative.png"}}`,
	}
	for _, input := range tests {
		var got media.Media
		if err := jsonv2.Unmarshal([]byte(input), &got); err == nil {
			t.Errorf("Unmarshal accepted %s", input)
		}
	}
}

func TestValidateRecursesIntoMetadata(t *testing.T) {
	m, err := media.NewBytes("image/png", []byte("png"))
	if err != nil {
		t.Fatal(err)
	}
	m.Metadata["bad"] = json.RawMessage(`{`)
	if err := m.Validate(); !errors.Is(err, metadata.ErrInvalidValue) {
		t.Fatalf("Validate error = %v, want metadata.ErrInvalidValue", err)
	}
	if _, err := jsonv2.Marshal(m); !errors.Is(err, metadata.ErrInvalidValue) {
		t.Fatalf("Marshal error = %v, want metadata.ErrInvalidValue", err)
	}
}

func TestRequireMIMERejectsUnknownWithoutInferringFromSource(t *testing.T) {
	value, err := media.NewURI("", "https://example.com/image.png")
	if err != nil {
		t.Fatal(err)
	}
	if mimeErr := value.RequireMIME(); !errors.Is(mimeErr, media.ErrInvalidMIME) {
		t.Fatalf("RequireMIME = %v, want ErrInvalidMIME", mimeErr)
	}
	encoded, err := jsonv2.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), `"mime"`) || value.MIME != "" {
		t.Fatalf("unknown MIME acquired a declaration: %s", encoded)
	}
	value.MIME = "image/png"
	if err := value.RequireMIME(); err != nil {
		t.Fatalf("declared MIME was rejected: %v", err)
	}
	var absent *media.Media
	if err := absent.RequireMIME(); !errors.Is(err, media.ErrNilMedia) {
		t.Fatalf("nil RequireMIME = %v, want ErrNilMedia", err)
	}
}

func TestTypeIsTheDeclarationWithoutParameters(t *testing.T) {
	for _, test := range []struct {
		declaration string
		want        media.Type
		topLevel    media.TopLevelType
		subtype     string
	}{
		{"image/png", "image/png", media.TopLevelImage, "png"},
		{"Audio/WAV; rate=16000", "audio/wav", media.TopLevelAudio, "wav"},
		{"application/vnd.api+json", "application/vnd.api+json", media.TopLevelApplication, "vnd.api+json"},
	} {
		mediaType, err := media.ParseType(test.declaration)
		if err != nil || mediaType != test.want || mediaType.TopLevel() != test.topLevel || mediaType.Subtype() != test.subtype {
			t.Errorf("ParseType(%q) = %q (%q, %q), %v", test.declaration, mediaType, mediaType.TopLevel(), mediaType.Subtype(), err)
		}
		if rebuilt := test.topLevel.Type(test.subtype); rebuilt != test.want {
			t.Errorf("%q.Type(%q) = %q", test.topLevel, test.subtype, rebuilt)
		}
		value, err := media.NewURI(test.declaration, "https://example.test/object")
		if err != nil || value.Type() != test.want {
			t.Errorf("Media.Type(%q) = %q, %v", test.declaration, value.Type(), err)
		}
	}
	for _, declaration := range []string{"", "image", "image/", "/png", "\x00"} {
		if mediaType, err := media.ParseType(declaration); !errors.Is(err, media.ErrInvalidMIME) {
			t.Errorf("ParseType(%q) = %q, %v", declaration, mediaType, err)
		}
	}
	if undeclared := (&media.Media{Source: media.Source{Kind: media.SourceURI, URI: "https://example.test"}}).Type(); undeclared != "" {
		t.Fatalf("undeclared Type = %q", undeclared)
	}
}

func TestDataURIEncodesOnlyDeclaredInlineBytes(t *testing.T) {
	value, err := media.NewBytes("image/png; name=pixel", []byte{0x89, 'P'})
	if err != nil {
		t.Fatal(err)
	}
	if uri, uriErr := value.DataURI(); uriErr != nil || uri != "data:image/png;base64,iVA=" {
		t.Fatalf("DataURI = %q, %v", uri, uriErr)
	}
	remote, err := media.NewURI("image/png", "https://example.test/pixel.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, uriErr := remote.DataURI(); !errors.Is(uriErr, media.ErrInvalidSource) {
		t.Fatalf("remote DataURI error = %v", uriErr)
	}
	undeclared, err := media.NewBytes("", []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	if _, uriErr := undeclared.DataURI(); !errors.Is(uriErr, media.ErrInvalidMIME) {
		t.Fatalf("undeclared DataURI error = %v", uriErr)
	}
}

func TestURLCarriesRemoteOrInlineMedia(t *testing.T) {
	remote, err := media.NewURI("image/png", "https://example.test/pixel.png")
	if err != nil {
		t.Fatal(err)
	}
	if url, urlErr := remote.URL(); urlErr != nil || url != "https://example.test/pixel.png" {
		t.Fatalf("remote URL = %q, %v", url, urlErr)
	}
	inline, err := media.NewBytes("image/png", []byte{0x89, 'P'})
	if err != nil {
		t.Fatal(err)
	}
	if url, urlErr := inline.URL(); urlErr != nil || url != "data:image/png;base64,iVA=" {
		t.Fatalf("inline URL = %q, %v", url, urlErr)
	}
	reference, err := media.NewReference("image/png", "file-123")
	if err != nil {
		t.Fatal(err)
	}
	if _, urlErr := reference.URL(); !errors.Is(urlErr, media.ErrInvalidSource) {
		t.Fatalf("reference URL error = %v", urlErr)
	}
}

func TestSourceSchemaUsesResourceURIOnlyForURIs(t *testing.T) {
	schema, err := jsonschema.For[media.Source]()
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		source media.Source
		valid  bool
	}{
		{media.Source{Kind: media.SourceURI, URI: "urn:文档"}, true},
		{media.Source{Kind: media.SourceURI, URI: "http://:8/doc"}, false},
		{media.Source{Kind: media.SourceReference, Ref: "http://:8/doc"}, true},
	} {
		encoded, err := jsonv2.Marshal(test.source)
		if err != nil {
			t.Fatal(err)
		}
		if direct, compiled := test.source.Validate() == nil, schema.Validate(encoded) == nil; direct != test.valid || compiled != test.valid {
			t.Fatalf("%s: direct=%t, schema=%t, want %t", encoded, direct, compiled, test.valid)
		}
	}
}

func TestDeclaredMIMEAndPublishedFormatAgree(t *testing.T) {
	schema, err := jsonschema.For[media.Media]()
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		declaration string
		valid       bool
	}{
		{"", true},
		{"audio/wav; rate=16000", true},
		{"image/png; name=\"a;b\"", true},
		{"text/plain;\u0085charset=utf-8", true},
		{"text/plain;\ufeffcharset=utf-8", false},
		{"image", false},
		{"image/png; name", false},
		{"text/plain; a=b; A=c", false},
	} {
		type wire media.Media
		item := wire{MIME: test.declaration, Source: media.Source{Kind: media.SourceURI, URI: "urn:doc"}}
		raw, err := jsonv2.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		if direct, compiled := jsonv2.Unmarshal(raw, new(media.Media)) == nil, schema.Validate(raw) == nil; direct != test.valid || compiled != test.valid {
			t.Errorf("%q: direct=%t, schema=%t, want %t", test.declaration, direct, compiled, test.valid)
		}
	}
}
