package openai_test

import (
	"errors"
	"testing"

	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/speech"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

func TestSpeechModel_Call_Mock(t *testing.T) {
	canned := []byte("FAKE-AUDIO-BYTES-FOR-TEST")
	srv := modeltest.BinaryServer(200, "audio/mpeg", canned)
	t.Cleanup(srv.Close)

	opts := speech.Options{Model: "tts-1"}
	err := opts.Validate()
	if err != nil {
		t.Fatal(err)
	}
	opts.Voice = "alloy"
	m, err := openaiprotocol.NewSpeechModel(t.Context(), openaiprotocol.SpeechModelConfig{
		Provider:       "openai",
		APIKey:         "test-key",
		DefaultOptions: opts,
		BaseURL:        srv.URL,
	})
	if err != nil {
		t.Fatal(err)
	}

	req, _ := speech.NewRequest("hello world")
	out, err := m.Call(t.Context(), req)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if out.Output == nil {
		t.Fatal("nil output")
	}

	limited, err := openaiprotocol.NewSpeechModel(t.Context(), openaiprotocol.SpeechModelConfig{
		Provider:         "openai",
		APIKey:           "test-key",
		DefaultOptions:   opts,
		BaseURL:          srv.URL,
		MaxResponseBytes: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = limited.Call(t.Context(), req); !errors.Is(err, speech.ErrInvalidResponse) {
		t.Fatalf("Call() with audio above the limit = %v, want %v", err, speech.ErrInvalidResponse)
	}
}

func TestSpeechModelConfigRejectsNegativeResponseLimit(t *testing.T) {
	opts := speech.Options{Model: "tts-1"}
	_, err := openaiprotocol.NewSpeechModel(t.Context(), openaiprotocol.SpeechModelConfig{
		Provider: "openai", APIKey: "test-key", DefaultOptions: opts, MaxResponseBytes: -1,
	})
	if err == nil {
		t.Fatal("NewSpeechModel accepted a negative response limit")
	}
}
