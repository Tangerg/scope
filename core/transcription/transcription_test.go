package transcription_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/transcription"
)

func TestModelFunc(t *testing.T) {
	want := errors.New("boom")
	model := transcription.ModelFunc(func(_ context.Context, request *transcription.Request) (*transcription.Response, error) {
		if request.Audio == nil {
			t.Fatal("audio is nil")
		}
		return nil, want
	})
	audio, err := media.NewBytes("audio/mpeg", []byte("audio"))
	if err != nil {
		t.Fatal(err)
	}
	request, _ := transcription.NewRequest(audio)
	if _, err := model.Call(t.Context(), request); !errors.Is(err, want) {
		t.Fatalf("Call error = %v, want %v", err, want)
	}
}

func TestOptionsAndRequestValidation(t *testing.T) {
	if err := (transcription.Options{Model: " model "}).Validate(); err == nil {
		t.Fatal("Options accepted model with surrounding whitespace")
	}
	if _, err := transcription.NewRequest(nil); err == nil {
		t.Fatal("NewRequest accepted nil audio")
	}
	if _, err := resolve(transcription.Options{}, transcription.Options{}); !errors.Is(err, transcription.ErrInvalidOptions) {
		t.Fatalf("Resolve without a model = %v; want ErrInvalidOptions", err)
	}
	if err := (*transcription.Request)(nil).Validate(); err == nil {
		t.Fatal("Validate accepted nil request")
	}
	audio, err := media.NewBytes("audio/mpeg", []byte("audio"))
	if err != nil {
		t.Fatal(err)
	}
	invalid := &transcription.Request{Audio: audio}
	invalid.Options = transcription.Options{Model: " model "}
	if err := invalid.Validate(); !errors.Is(err, transcription.ErrInvalidRequest) {
		t.Fatalf("Validate accepted model with surrounding whitespace: %v", err)
	}
	invalid.Options = transcription.Options{Language: " en "}
	if err := invalid.Validate(); !errors.Is(err, transcription.ErrInvalidRequest) {
		t.Fatalf("Validate accepted language with surrounding whitespace: %v", err)
	}
	if _, err := resolve(transcription.Options{}, transcription.Options{Language: " en "}); !errors.Is(err, transcription.ErrInvalidOptions) {
		t.Fatalf("Resolve accepted an invalid override: %v", err)
	}
	options := new(transcription.Options)
	if err := options.Extensions.Set("provider/value", func() {}); err == nil || !options.Extensions.IsZero() {
		t.Fatalf("failed SetExtension mutated options: %#v, %v", options.Extensions, err)
	}
	if _, err := resolve(transcription.Options{Model: " base"}, transcription.Options{}); err == nil {
		t.Fatal("Resolve accepted invalid base options")
	}
}

func TestRequestRequiresDeclaredMIME(t *testing.T) {
	audio, err := media.NewURI("", "https://example.com/voice.mp3")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := transcription.NewRequest(audio); !errors.Is(err, media.ErrInvalidMIME) {
		t.Fatalf("NewRequest accepted unknown MIME: %v", err)
	}
}

func TestResponseValidation(t *testing.T) {
	output, err := transcription.NewOutput("", metadata.Map{})
	if err != nil {
		t.Fatalf("NewOutput rejected empty transcript: %v", err)
	}
	if _, err := transcription.NewResponse(output, &transcription.ResponseMetadata{}); err != nil {
		t.Fatal(err)
	}
}

func TestOptionsResolveAndCopies(t *testing.T) {
	base := transcription.Options{
		Model:      "base",
		Extensions: mustExtensions(t, map[string]any{"provider/base": true}),
	}
	resolved, err := resolve(base, transcription.Options{
		Model: "override", Language: "en",
		Extensions: mustExtensions(t, map[string]any{"provider/override": true}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Model != "override" || resolved.Language != "en" ||
		!mustDecode[bool](t, resolved.Extensions, "provider/base") ||
		!mustDecode[bool](t, resolved.Extensions, "provider/override") {
		t.Fatalf("Resolve = %#v", resolved)
	}
	clone := resolved.Clone()
	if err := clone.Extensions.Set("provider/base", false); err != nil {
		t.Fatal(err)
	}
	if !mustDecode[bool](t, resolved.Extensions, "provider/base") {
		t.Fatal("Options.Clone aliases source state")
	}
}

func mustExtensions(t *testing.T, values map[string]any) metadata.Extensions {
	t.Helper()
	var output metadata.Extensions
	for key, value := range values {
		if err := output.Set(key, value); err != nil {
			t.Fatal(err)
		}
	}
	return output
}

func mustDecode[T any](t *testing.T, values metadata.Extensions, key string) T {
	t.Helper()
	value, ok, err := values.Decode[T](key)
	if err != nil || !ok {
		t.Fatalf("metadata.Decode(%q) = %#v, %t, %v", key, value, ok, err)
	}
	return value
}

func TestResponseErrorBoundaries(t *testing.T) {
	output, _ := transcription.NewOutput("scope", metadata.Map{})
	if _, err := transcription.NewResponse(nil, &transcription.ResponseMetadata{}); err == nil {
		t.Fatal("NewResponse accepted nil output")
	}
	if _, err := transcription.NewResponse(output, nil); err != nil {
		t.Fatalf("NewResponse rejected optional metadata: %v", err)
	}
	if _, err := transcription.NewResponse(output, &transcription.ResponseMetadata{Model: " padded "}); !errors.Is(err, transcription.ErrInvalidResponse) {
		t.Fatalf("NewResponse metadata error = %v, want %v", err, transcription.ErrInvalidResponse)
	}
}

func resolve(defaults, override transcription.Options) (transcription.Options, error) {
	request := &transcription.Request{Audio: &media.Media{MIME: "audio/mpeg", Source: media.Source{Kind: media.SourceURI, URI: "https://example.test/audio.mp3"}}, Options: override}
	resolved, err := request.Resolve(defaults)
	if err != nil {
		return transcription.Options{}, err
	}
	return resolved.Options, nil
}

func TestResolveRefusesAnInvalidRequest(t *testing.T) {
	for _, request := range []*transcription.Request{nil, {}} {
		if _, err := request.Resolve(transcription.Options{Model: "model"}); !errors.Is(err, transcription.ErrInvalidRequest) {
			t.Fatalf("Resolve(%#v) error = %v", request, err)
		}
	}
}
