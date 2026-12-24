package google_test

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/speech"
	"github.com/Tangerg/scope/models/google"
	"github.com/Tangerg/scope/models/google/vertexai"
)

type speechSynthesis interface {
	speech.Model
	speech.Streamer
}

func newSpeech(t *testing.T, provider string, server *httptest.Server) speechSynthesis {
	t.Helper()
	options := speech.Options{Model: google.ModelGemini38FlashTTS}
	if provider == "google" {
		model, err := google.NewSpeechModel(t.Context(), google.SpeechModelConfig{APIKey: "test", BaseURL: server.URL, HTTPClient: server.Client(), DefaultOptions: options})
		if err != nil {
			t.Fatal(err)
		}
		return model
	}
	model, err := vertexai.NewSpeechModel(t.Context(), vertexai.SpeechModelConfig{Client: vertexai.ClientConfig{Project: "project", Location: "global", BaseURL: server.URL, HTTPClient: server.Client()}, DefaultOptions: options})
	if err != nil {
		t.Fatal(err)
	}
	return model
}

func writeSpeechAudio(w http.ResponseWriter, audio string) {
	fmt.Fprintf(w, "data: {\"modelVersion\":\"served-model\",\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"inlineData\":{\"mimeType\":\"audio/L16;rate=24000\",\"data\":%q}}]}}]}\n\n", base64.StdEncoding.EncodeToString([]byte(audio)))
}

func TestSpeechAnswersWholeOrInChunks(t *testing.T) {
	for _, provider := range []string{"google", "vertexai"} {
		t.Run(provider, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, method, _ := strings.Cut(r.URL.Path, "/"+google.ModelGemini38FlashTTS+":")
				switch method {
				case "generateContent":
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, `{"modelVersion":"served-model","candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"audio/wav","data":%q}}]},"finishReason":"STOP"}],"usageMetadata":{"totalTokenCount":12}}`, base64.StdEncoding.EncodeToString([]byte("whole")))
				case "streamGenerateContent":
					w.Header().Set("Content-Type", "text/event-stream")
					writeSpeechAudio(w, "first")
					writeSpeechAudio(w, "second")
					fmt.Fprint(w, "data: {\"candidates\":[{\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"totalTokenCount\":12}}\n\n")
				default:
					t.Errorf("wrong endpoint: %s", r.URL.Path)
				}
			}))
			defer server.Close()
			assertFinalMetadata := func(t *testing.T, metadata *speech.ResponseMetadata) {
				t.Helper()
				native, found, err := metadata.Extra.Decode[map[string]any](provider + "/speech_response")
				if err != nil || !found || native["usageMetadata"] == nil || metadata.Model != "served-model" {
					t.Fatalf("final metadata = %+v, native = %v, %v", metadata, native, err)
				}
			}
			model := newSpeech(t, provider, server)
			request := &speech.Request{Text: "hello"}
			whole, err := model.Call(t.Context(), request)
			if err != nil {
				t.Fatal(err)
			}
			if string(whole.Output.Audio) != "whole" || whole.Output.MIME != "audio/wav" {
				t.Fatalf("whole answer = %+v", whole.Output)
			}
			assertFinalMetadata(t, whole.Metadata)
			var chunks []string
			var last *speech.Response
			for chunk, err := range model.Stream(t.Context(), request) {
				if err != nil {
					t.Fatal(err)
				}
				if chunk.Output.MIME != "audio/l16; rate=24000" {
					t.Fatalf("chunk type = %q", chunk.Output.MIME)
				}
				chunks = append(chunks, string(chunk.Output.Audio))
				last = chunk
			}
			if !slices.Equal(chunks, []string{"first", "second"}) {
				t.Fatalf("chunks = %q", chunks)
			}
			assertFinalMetadata(t, last.Metadata)
		})
	}
}

func TestSpeechStreamRejectsIncompleteResults(t *testing.T) {
	for _, provider := range []string{"google", "vertexai"} {
		for ending, want := range map[string]invocation.FailureKind{
			"truncated": invocation.FailureUnknown, "provider error": invocation.FailureFailed, "bare provider error": invocation.FailureFailed,
			"blocked": invocation.FailureFailed, "empty": invocation.FailureUnknown, "null candidate": invocation.FailureUnknown,
			"scalar candidate": invocation.FailureUnknown, "null part": invocation.FailureUnknown,
		} {
			t.Run(provider+"/"+ending, func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "text/event-stream")
					if ending != "empty" {
						writeSpeechAudio(w, "first")
						writeSpeechAudio(w, "second")
					}
					switch ending {
					case "provider error":
						fmt.Fprint(w, "data: {\"error\":{\"code\":500,\"message\":\"failed\",\"status\":\"INTERNAL\"}}\n\n")
					case "bare provider error":
						fmt.Fprint(w, "{\"error\":{\"code\":500,\"message\":\"failed\",\"status\":\"INTERNAL\"}}\n\n")
					case "null candidate":
						fmt.Fprint(w, "data: {\"candidates\":[null]}\n\n")
					case "scalar candidate":
						fmt.Fprint(w, "data: {\"candidates\":[1]}\n\n")
					case "null part":
						fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"parts\":[null]}}]}\n\n")
					case "blocked":
						fmt.Fprint(w, "data: {\"candidates\":[{\"finishReason\":\"SAFETY\"}]}\n\n")
					case "empty":
						fmt.Fprint(w, "data: {\"candidates\":[{\"finishReason\":\"STOP\"}]}\n\n")
					}
				}))
				defer server.Close()
				var streamErr error
				failures := 0
				for _, err := range newSpeech(t, provider, server).Stream(t.Context(), &speech.Request{Text: "hello"}) {
					if err != nil {
						streamErr = err
						failures++
					}
				}
				if invocation.ClassifyFailure(streamErr) != want || failures != 1 {
					t.Fatalf("incomplete stream failures = %d, last = %v, want %s", failures, streamErr, want)
				}
				if ending == "truncated" && !errors.Is(streamErr, io.ErrUnexpectedEOF) {
					t.Fatalf("truncation error = %v", streamErr)
				}
			})
		}
	}
}

func TestSpeechReleasesTransport(t *testing.T) {
	for _, provider := range []string{"google", "vertexai"} {
		for _, operation := range []string{"call cancel", "stream cancel", "early stop"} {
			t.Run(provider+"/"+operation, func(t *testing.T) {
				started := make(chan struct{})
				closed := make(chan struct{})
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if operation == "call cancel" {
						w.Header().Set("Content-Type", "application/json")
						fmt.Fprint(w, `{"candidates":[`)
					} else {
						w.Header().Set("Content-Type", "text/event-stream")
						writeSpeechAudio(w, "first")
						writeSpeechAudio(w, "second")
					}
					w.(http.Flusher).Flush()
					close(started)
					<-r.Context().Done()
					close(closed)
				}))
				defer server.Close()
				model := newSpeech(t, provider, server)
				request := &speech.Request{Text: "hello"}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if operation == "call cancel" {
					done := make(chan error, 1)
					go func() {
						response, err := model.Call(ctx, request)
						if response != nil {
							err = fmt.Errorf("partial answer returned")
						}
						done <- err
					}()
					select {
					case <-started:
					case <-time.After(5 * time.Second):
						t.Fatal("request did not start")
					}
					cancel()
					select {
					case err := <-done:
						if !errors.Is(err, context.Canceled) {
							t.Fatalf("cancel error=%v", err)
						}
					case <-time.After(5 * time.Second):
						t.Fatal("call did not stop")
					}
				} else {
					var streamErr error
					for _, err := range model.Stream(ctx, request) {
						if err != nil {
							streamErr = err
							break
						}
						if operation == "early stop" {
							break
						}
						cancel()
					}
					if operation == "stream cancel" && !errors.Is(streamErr, context.Canceled) {
						t.Fatalf("cancel error=%v", streamErr)
					}
				}
				select {
				case <-closed:
				case <-time.After(5 * time.Second):
					t.Fatal("transport remained open")
				}
			})
		}
	}
}
