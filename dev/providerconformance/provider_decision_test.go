package providerconformance_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/image"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/rerank"
	"github.com/Tangerg/scope/core/speech"
	"github.com/Tangerg/scope/core/transcription"
	"github.com/Tangerg/scope/models/assemblyai"
	"github.com/Tangerg/scope/models/blackforestlabs"
	"github.com/Tangerg/scope/models/cohere"
	"github.com/Tangerg/scope/models/deepgram"
	"github.com/Tangerg/scope/models/deepseek"
	"github.com/Tangerg/scope/models/elevenlabs"
	"github.com/Tangerg/scope/models/gladia"
	"github.com/Tangerg/scope/models/google"
	"github.com/Tangerg/scope/models/jina"
	"github.com/Tangerg/scope/models/luma"
	"github.com/Tangerg/scope/models/minimax"
	"github.com/Tangerg/scope/models/mistral"
	"github.com/Tangerg/scope/models/moonshot"
	"github.com/Tangerg/scope/models/nomic"
	"github.com/Tangerg/scope/models/ollama"
	"github.com/Tangerg/scope/models/openai"
	"github.com/Tangerg/scope/models/perplexity"
	"github.com/Tangerg/scope/models/prodia"
	"github.com/Tangerg/scope/models/replicate"
	"github.com/Tangerg/scope/models/revai"
	"github.com/Tangerg/scope/models/voyage"
	"github.com/Tangerg/scope/models/xiaomi"
)

const futureModel = "future-model"

// A providerDecision is a call with a model and values that this module does
// not know. The provider has to receive all of want, because it alone decides
// what it accepts.
type providerDecision struct {
	name string
	send func(ctx context.Context, base string) error
	want []string
}

func TestChatProviderDecidesOnModelsAndValues(t *testing.T) {
	checkProviderDecisions(t, []providerDecision{
		{name: "deepseek", send: func(ctx context.Context, base string) error {
			return sendChat(ctx)(deepseek.NewChatCompletions(ctx, deepseek.ChatCompletionsConfig{APIKey: "test", BaseURL: base, DefaultOptions: chat.Options{
				Model: futureModel, TopP: new(0.8), Stop: numberedTexts(17),
			}}))
		}, want: []string{`"top_p":0.8`, `"text-17"`}},
		{name: "minimax", send: func(ctx context.Context, base string) error {
			return sendChat(ctx)(minimax.NewChatCompletions(ctx, minimax.ChatCompletionsConfig{APIKey: "test", BaseURL: base, DefaultOptions: chat.Options{
				Model: futureModel, Temperature: new(1.9), ReasoningEffort: "future-effort",
				Extensions: extension(t, minimax.RequestExtensionKey, `{"thinking":"future-thinking","service_tier":"future-tier"}`),
			}}))
		}, want: []string{`"temperature":1.9`, `"future-effort"`, `"future-thinking"`, `"future-tier"`}},
		{name: "mistral", send: func(ctx context.Context, base string) error {
			return sendChat(ctx)(mistral.NewChat(ctx, mistral.ChatConfig{APIKey: "test", BaseURL: base, DefaultOptions: chat.Options{
				Model: futureModel, Temperature: new(1.9), ReasoningEffort: "future-effort",
			}}))
		}, want: []string{`"temperature":1.9`, `"future-effort"`}},
		{name: "moonshot", send: func(ctx context.Context, base string) error {
			return sendChat(ctx)(moonshot.NewChatCompletions(ctx, moonshot.ChatCompletionsConfig{APIKey: "test", BaseURL: base, DefaultOptions: chat.Options{
				Model: futureModel, Temperature: new(1.9), ReasoningEffort: "future-effort",
			}}))
		}, want: []string{`"temperature":1.9`, `"future-effort"`}},
		{name: "ollama", send: func(ctx context.Context, base string) error {
			return sendChat(ctx)(ollama.NewChat(ctx, ollama.ChatConfig{BaseURL: base, DefaultOptions: chat.Options{
				Model: futureModel, ReasoningEffort: "future-effort",
				Extensions: extension(t, ollama.RequestExtensionKey, `{"logprobs":true,"top_logprobs":40}`),
			}}))
		}, want: []string{`"think":"future-effort"`, `"top_logprobs":40`}},
		{name: "perplexity", send: func(ctx context.Context, base string) error {
			return sendChat(ctx)(perplexity.NewResponses(ctx, perplexity.ResponsesConfig{APIKey: "test", BaseURL: base, DefaultOptions: chat.Options{
				Model: futureModel, Extensions: extension(t, perplexity.RequestExtensionKey, `{"effort":"future-effort","max_steps":0}`),
			}}))
		}, want: []string{`"effort":"future-effort"`, `"max_steps":0`}},
		{name: "xiaomi", send: func(ctx context.Context, base string) error {
			return sendChat(ctx)(xiaomi.NewChatCompletions(ctx, xiaomi.ChatCompletionsConfig{APIKey: "test", BaseURL: base, DefaultOptions: chat.Options{
				Model: futureModel, Temperature: new(1.9), Extensions: extension(t, xiaomi.RequestExtensionKey, `{"thinking":"disabled"}`),
			}}))
		}, want: []string{`"temperature":1.9`}},
	})
}

func TestEmbeddingProviderDecidesOnModelsAndValues(t *testing.T) {
	checkProviderDecisions(t, []providerDecision{
		{name: "cohere", send: func(ctx context.Context, base string) error {
			return sendEmbedding(ctx, 200)(cohere.NewEmbeddingModel(ctx, cohere.EmbeddingModelConfig{APIKey: "test", BaseURL: base, DefaultOptions: embedding.Options{
				Model: futureModel, Extensions: extension(t, cohere.EmbeddingRequestExtensionKey, `{"input_type":"future-type","truncate":"future-end","priority":5000}`),
			}}))
		}, want: []string{`"text-200"`, `"future-type"`, `"future-end"`, `"priority":5000`}},
		{name: "jina", send: func(ctx context.Context, base string) error {
			return sendEmbedding(ctx, 3000)(jina.NewEmbeddingModel(ctx, jina.EmbeddingModelConfig{APIKey: "test", BaseURL: base, DefaultOptions: embedding.Options{
				Model: futureModel, Extensions: extension(t, jina.EmbeddingRequestExtensionKey, `{"task":"future-task"}`),
			}}))
		}, want: []string{`"text-3000"`, `"future-task"`}},
		{name: "nomic", send: func(ctx context.Context, base string) error {
			return sendEmbedding(ctx, 1)(nomic.NewEmbeddingModel(ctx, nomic.EmbeddingModelConfig{APIKey: "test", BaseURL: base, DefaultOptions: embedding.Options{
				Model: futureModel, Extensions: extension(t, nomic.EmbeddingRequestExtensionKey, `{"task_type":"future-task","long_text_mode":"future-mode"}`),
			}}))
		}, want: []string{`"future-task"`, `"future-mode"`}},
		{name: "voyage", send: func(ctx context.Context, base string) error {
			return sendEmbedding(ctx, 1001)(voyage.NewEmbeddingModel(ctx, voyage.EmbeddingModelConfig{APIKey: "test", BaseURL: base, DefaultOptions: embedding.Options{
				Model: futureModel, Extensions: extension(t, voyage.EmbeddingRequestExtensionKey, `{"input_type":"future-type"}`),
			}}))
		}, want: []string{`"text-1001"`, `"future-type"`}},
	})
}

func TestRerankProviderDecidesOnModelsAndValues(t *testing.T) {
	checkProviderDecisions(t, []providerDecision{
		{name: "cohere", send: func(ctx context.Context, base string) error {
			return sendRerank(ctx, 1001)(cohere.NewRerankModel(ctx, cohere.RerankModelConfig{APIKey: "test", BaseURL: base, DefaultOptions: rerank.Options{
				Model: futureModel, Extensions: extension(t, cohere.RerankRequestExtensionKey, `{"priority":5000}`),
			}}))
		}, want: []string{`"text-1001"`, `"priority":5000`}},
		{name: "voyage", send: func(ctx context.Context, base string) error {
			return sendRerank(ctx, 1001)(voyage.NewRerankModel(ctx, voyage.RerankModelConfig{APIKey: "test", BaseURL: base, DefaultOptions: rerank.Options{Model: futureModel}}))
		}, want: []string{`"text-1001"`}},
	})
}

func TestImageProviderDecidesOnModelsAndValues(t *testing.T) {
	checkProviderDecisions(t, []providerDecision{
		{name: "blackforestlabs", send: func(ctx context.Context, base string) error {
			return sendImage(ctx)(blackforestlabs.NewImageModel(ctx, blackforestlabs.ImageModelConfig{APIKey: "test", BaseURL: base, OutputOrigins: []string{base}, DefaultOptions: image.Options{
				Model: futureModel, OutputFormat: "image/avif",
				Extensions: extension(t, blackforestlabs.ImageRequestExtensionKey, `{"steps":1000,"safety_tolerance":99,"resolution":"future-resolution","mode":"future-mode"}`),
			}}))
		}, want: []string{`"avif"`, `"steps":1000`, `"safety_tolerance":99`, `"future-resolution"`, `"future-mode"`}},
		{name: "google", send: func(ctx context.Context, base string) error {
			return sendImage(ctx)(google.NewImageModel(ctx, google.ImageModelConfig{APIKey: "test", BaseURL: base, DefaultOptions: image.Options{
				Model: futureModel, Extensions: extension(t, google.ImageRequestExtensionKey, `{"aspect_ratio":"99:1","image_size":"64K"}`),
			}}))
		}, want: []string{`"99:1"`, `"64K"`}},
		{name: "luma", send: func(ctx context.Context, base string) error {
			return sendImage(ctx)(luma.NewImageModel(ctx, luma.ImageModelConfig{APIKey: "test", BaseURL: base, OutputOrigins: []string{base}, DefaultOptions: image.Options{
				Model: futureModel, OutputFormat: "image/avif",
				Extensions: extension(t, luma.ImageRequestExtensionKey, `{"aspect_ratio":"99:1","image_ref":[`+strings.Repeat(`{"file_id":"file"},`, 11)+`{"url":"https://assets.example/ref-12","media_type":"image/avif"}]}`),
			}}))
		}, want: []string{`"output_format":"avif"`, `"99:1"`, `/ref-12"`, `"media_type":"image/avif"`}},
		{name: "openai", send: func(ctx context.Context, base string) error {
			return sendImage(ctx)(openai.NewImageModel(ctx, openai.ImageModelConfig{APIKey: "test", BaseURL: base, DefaultOptions: image.Options{
				Model: futureModel, OutputFormat: "image/avif", Extensions: extension(t, "openai/image_request", `{"quality":"future-quality"}`),
			}}))
		}, want: []string{`"output_format":"avif"`, `"future-quality"`}},
		{name: "prodia", send: func(ctx context.Context, base string) error {
			return sendImage(ctx)(prodia.NewImageModel(ctx, prodia.ImageModelConfig{APIKey: "test", BaseURL: base, DefaultOptions: image.Options{
				Model: futureModel, OutputFormat: "image/avif",
			}}))
		}, want: []string{`Accept: image/avif`}},
		{name: "replicate", send: func(ctx context.Context, base string) error {
			return sendImage(ctx)(replicate.NewImageModel(ctx, replicate.ImageModelConfig{
				APIKey: "test", BaseURL: base, InputSchema: replicate.ImageInputSchema{PromptKey: "prompt", OutputKind: replicate.FileOutputURI},
				DefaultOptions: image.Options{
					Model:      "future-owner/" + futureModel,
					Extensions: extension(t, replicate.ImageRequestExtensionKey, `{"webhook":"https://hooks.example/done","webhook_events_filter":["future-event"]}`),
				},
			}))
		}, want: []string{`"future-event"`}},
	})
}

func TestSpeechProviderDecidesOnModelsAndValues(t *testing.T) {
	checkProviderDecisions(t, []providerDecision{
		{name: "deepgram", send: func(ctx context.Context, base string) error {
			return sendSpeech(ctx)(deepgram.NewSpeechModel(ctx, deepgram.SpeechModelConfig{APIKey: "test", BaseURL: base, DefaultOptions: speech.Options{
				Model: futureModel, OutputFormat: "future-format", Speed: 9, Extensions: extension(t, deepgram.SpeechRequestExtensionKey, `{"sample_rate":1,"bit_rate":2}`),
			}}))
		}, want: []string{`encoding=future-format`, `speed=9`, `sample_rate=1`, `bit_rate=2`}},
		{name: "elevenlabs", send: func(ctx context.Context, base string) error {
			return sendSpeech(ctx)(elevenlabs.NewSpeechModel(ctx, elevenlabs.SpeechModelConfig{APIKey: "test", BaseURL: base, DefaultOptions: speech.Options{
				Model: futureModel, Voice: "voice", OutputFormat: "future-format",
				Extensions: extension(t, elevenlabs.SpeechRequestExtensionKey, `{"optimize_streaming_latency":9,"apply_text_normalization":"future-mode","voice_settings":{"stability":7}}`),
			}}))
		}, want: []string{`output_format=future-format`, `optimize_streaming_latency=9`, `"future-mode"`, `"stability":7`}},
		{name: "google", send: func(ctx context.Context, base string) error {
			return sendSpeech(ctx)(google.NewSpeechModel(ctx, google.SpeechModelConfig{APIKey: "test", BaseURL: base, DefaultOptions: speech.Options{
				Model: futureModel, Voice: "future-voice",
			}}))
		}, want: []string{`"future-voice"`}},
	})
}

func TestTranscriptionProviderDecidesOnModelsAndValues(t *testing.T) {
	checkProviderDecisions(t, []providerDecision{
		{name: "assemblyai", send: func(ctx context.Context, base string) error {
			return sendTranscription(ctx)(assemblyai.NewTranscriptionModel(ctx, assemblyai.TranscriptionModelConfig{APIKey: "test", BaseURL: base, DefaultOptions: transcription.Options{
				Model: futureModel, Language: "future-language", Extensions: extension(t, assemblyai.RequestExtensionKey, `{"temperature":9,"speech_threshold":9,"domain":"future-domain"}`),
			}}))
		}, want: []string{`"future-language"`, `"temperature":9`, `"speech_threshold":9`, `"future-domain"`}},
		{name: "deepgram", send: func(ctx context.Context, base string) error {
			return sendTranscription(ctx)(deepgram.NewTranscriptionModel(ctx, deepgram.TranscriptionModelConfig{APIKey: "test", BaseURL: base, DefaultOptions: transcription.Options{
				Model: futureModel, Extensions: extension(t, deepgram.TranscriptionRequestExtensionKey, `{"summarize":"v1","tier":"future-tier"}`),
			}}))
		}, want: []string{`summarize=v1`, `tier=future-tier`}},
		{name: "elevenlabs", send: func(ctx context.Context, base string) error {
			return sendTranscription(ctx)(elevenlabs.NewTranscriptionModel(ctx, elevenlabs.TranscriptionModelConfig{APIKey: "test", BaseURL: base, DefaultOptions: transcription.Options{
				Model: futureModel, Extensions: extension(t, elevenlabs.TranscriptionRequestExtensionKey, `{"num_speakers":99,"timestamps_granularity":"future-granularity","file_format":"future-format"}`),
			}}))
		}, want: []string{`99`, `future-granularity`, `future-format`}},
		{name: "gladia", send: func(ctx context.Context, base string) error {
			return sendTranscription(ctx)(gladia.NewTranscriptionModel(ctx, gladia.TranscriptionModelConfig{APIKey: "test", BaseURL: base, DefaultOptions: transcription.Options{
				Model: futureModel, Language: "future-language", Extensions: extension(t, gladia.RequestExtensionKey, `{"summarization":true,"summarization_config":{"type":"future-type"}}`),
			}}))
		}, want: []string{`"future-language"`, `"future-type"`}},
		{name: "revai", send: func(ctx context.Context, base string) error {
			return sendTranscription(ctx)(revai.NewTranscriptionModel(ctx, revai.TranscriptionModelConfig{APIKey: "test", BaseURL: base, DefaultOptions: transcription.Options{
				Model: futureModel, Language: "future-language", Extensions: extension(t, revai.RequestExtensionKey, `{"diarization_type":"future-type","speaker_channels_count":99}`),
			}}))
		}, want: []string{`"future-language"`, `"future-type"`, `"speaker_channels_count":99`}},
	})
}

func checkProviderDecisions(t *testing.T, tests []providerDecision) {
	t.Helper()
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			received := make(chan string, 1)
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				body, err := io.ReadAll(request.Body)
				if err != nil {
					t.Error(err)
				}
				if request.URL.Path == "/upload" {
					writer.Header().Set("Content-Type", "application/json")
					fmt.Fprint(writer, `{"upload_url":"https://assets.example/audio","audio_url":"https://assets.example/audio"}`)
					return
				}
				select {
				case received <- fmt.Sprintf("%s\nAccept: %s\n%s", request.RequestURI, request.Header.Get("Accept"), body):
				default:
					t.Error("the refused request was sent again")
				}
				writer.WriteHeader(http.StatusBadRequest)
			}))
			t.Cleanup(server.Close)

			err := test.send(t.Context(), server.URL)
			select {
			case request := <-received:
				for _, part := range append(test.want, futureModel) {
					if !strings.Contains(request, part) {
						t.Errorf("the request lacks %s:\n%.2000s", part, request)
					}
				}
			default:
				t.Fatalf("the provider was not asked: %v", err)
			}
			if kind := invocation.ClassifyFailure(err); kind != invocation.FailureFailed {
				t.Errorf("the refusal of the provider became %q: %v", kind, err)
			}
		})
	}
}

func extension(t *testing.T, key, value string) metadata.Extensions {
	t.Helper()
	var extensions metadata.Extensions
	if err := extensions.Set(key, json.RawMessage(value)); err != nil {
		t.Fatal(err)
	}
	return extensions
}

func numberedTexts(count int) []string {
	texts := make([]string, count)
	for index := range texts {
		texts[index] = fmt.Sprintf("text-%d", index+1)
	}
	return texts
}

func sendChat(ctx context.Context) func(chat.Model, error) error {
	return func(model chat.Model, err error) error {
		if err != nil {
			return err
		}
		_, err = model.Call(ctx, &chat.Request{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("hello"))}})
		return err
	}
}

func sendEmbedding(ctx context.Context, texts int) func(embedding.Model, error) error {
	return func(model embedding.Model, err error) error {
		if err != nil {
			return err
		}
		_, err = model.Call(ctx, &embedding.Request{Texts: numberedTexts(texts)})
		return err
	}
}

func sendRerank(ctx context.Context, documents int) func(rerank.Model, error) error {
	return func(model rerank.Model, err error) error {
		if err != nil {
			return err
		}
		_, err = model.Call(ctx, &rerank.Request{Query: "query", Documents: numberedTexts(documents)})
		return err
	}
}

func sendImage(ctx context.Context) func(image.Model, error) error {
	return func(model image.Model, err error) error {
		if err != nil {
			return err
		}
		_, err = model.Call(ctx, &image.Request{Prompt: "landscape"})
		return err
	}
}

func sendSpeech(ctx context.Context) func(speech.Model, error) error {
	return func(model speech.Model, err error) error {
		if err != nil {
			return err
		}
		_, err = model.Call(ctx, &speech.Request{Text: "hello"})
		return err
	}
}

func sendTranscription(ctx context.Context) func(transcription.Model, error) error {
	return func(model transcription.Model, err error) error {
		if err != nil {
			return err
		}
		audio, err := media.NewBytes("audio/wav", []byte("audio"))
		if err != nil {
			return err
		}
		_, err = model.Call(ctx, &transcription.Request{Audio: audio})
		return err
	}
}
