package providerconformance_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/image"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/moderation"
	"github.com/Tangerg/scope/core/rerank"
	"github.com/Tangerg/scope/core/speech"
	"github.com/Tangerg/scope/core/transcription"
	"github.com/Tangerg/scope/httpguard"
	"github.com/Tangerg/scope/models/anthropic"
	"github.com/Tangerg/scope/models/bedrock"
	"github.com/Tangerg/scope/models/cohere"
	"github.com/Tangerg/scope/models/deepgram"
	"github.com/Tangerg/scope/models/elevenlabs"
	"github.com/Tangerg/scope/models/jina"
	"github.com/Tangerg/scope/models/mistral"
	"github.com/Tangerg/scope/models/nomic"
	"github.com/Tangerg/scope/models/ollama"
	"github.com/Tangerg/scope/models/openai"
	"github.com/Tangerg/scope/models/prodia"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
	"github.com/Tangerg/scope/models/voyage"
)

type invocationBoundaryTransport func(*http.Request) (*http.Response, error)

func (i invocationBoundaryTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.Body != nil {
		defer request.Body.Close()
	}
	return i(request)
}

func refusedConnections(cause error) *http.Transport {
	return &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) { return nil, cause }}
}

type invocationBoundaryBody struct{ cause error }

func (i invocationBoundaryBody) Read([]byte) (int, error) { return 0, i.cause }
func (i invocationBoundaryBody) Close() error             { return nil }

type boundaryCall func(ctx context.Context, invalid bool) error

type invocationBoundaryBinding struct {
	name   string
	retry  bool
	create func(*http.Client) boundaryCall
}

func invocationBoundaryBindings(t *testing.T) []invocationBoundaryBinding {
	t.Helper()
	audio, err := media.NewBytes("audio/wav", []byte("audio"))
	if err != nil {
		t.Fatal(err)
	}
	chatCall := func(model chat.Model, constructionErr error) boundaryCall {
		if constructionErr != nil {
			t.Fatal(constructionErr)
		}
		return func(ctx context.Context, invalid bool) error {
			request := &chat.Request{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("hello"))}}
			if invalid {
				request = &chat.Request{}
			}
			_, err := model.Call(ctx, request)
			return err
		}
	}
	countCall := func(counter chat.InputTokenCounter, constructionErr error) boundaryCall {
		if constructionErr != nil {
			t.Fatal(constructionErr)
		}
		return func(ctx context.Context, invalid bool) error {
			request := &chat.Request{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("hello"))}}
			if invalid {
				request = &chat.Request{}
			}
			_, err := counter.CountInputTokens(ctx, request)
			return err
		}
	}
	embeddingCall := func(model embedding.Model, constructionErr error) boundaryCall {
		if constructionErr != nil {
			t.Fatal(constructionErr)
		}
		return func(ctx context.Context, invalid bool) error {
			request := &embedding.Request{Texts: []string{"text"}}
			if invalid {
				request = &embedding.Request{}
			}
			_, err := model.Call(ctx, request)
			return err
		}
	}
	imageCall := func(model image.Model, constructionErr error) boundaryCall {
		if constructionErr != nil {
			t.Fatal(constructionErr)
		}
		return func(ctx context.Context, invalid bool) error {
			request := &image.Request{Prompt: "landscape"}
			if invalid {
				request = &image.Request{}
			}
			_, err := model.Call(ctx, request)
			return err
		}
	}
	moderationCall := func(model moderation.Model, constructionErr error) boundaryCall {
		if constructionErr != nil {
			t.Fatal(constructionErr)
		}
		return func(ctx context.Context, invalid bool) error {
			request := &moderation.Request{Texts: []string{"text"}}
			if invalid {
				request = &moderation.Request{}
			}
			_, err := model.Call(ctx, request)
			return err
		}
	}
	rerankCall := func(model rerank.Model, constructionErr error) boundaryCall {
		if constructionErr != nil {
			t.Fatal(constructionErr)
		}
		return func(ctx context.Context, invalid bool) error {
			request := &rerank.Request{Query: "query", Documents: []string{"document"}}
			if invalid {
				request = &rerank.Request{}
			}
			_, err := model.Call(ctx, request)
			return err
		}
	}
	speechCall := func(model speech.Model, constructionErr error) boundaryCall {
		if constructionErr != nil {
			t.Fatal(constructionErr)
		}
		return func(ctx context.Context, invalid bool) error {
			request := &speech.Request{Text: "hello"}
			if invalid {
				request = &speech.Request{}
			}
			_, err := model.Call(ctx, request)
			return err
		}
	}
	transcribeCall := func(model transcription.Model, constructionErr error) boundaryCall {
		if constructionErr != nil {
			t.Fatal(constructionErr)
		}
		return func(ctx context.Context, invalid bool) error {
			request := &transcription.Request{Audio: audio}
			if invalid {
				request = &transcription.Request{}
			}
			_, err := model.Call(ctx, request)
			return err
		}
	}
	cohereOptions := embedding.Options{Model: "embed-v4.0"}
	if err := cohereOptions.Extensions.Set(cohere.EmbeddingRequestExtensionKey, cohere.EmbeddingRequestOptions{InputType: "search_document"}); err != nil {
		t.Fatal(err)
	}
	return []invocationBoundaryBinding{
		{name: "openai-chat-completions", retry: true, create: func(client *http.Client) boundaryCall {
			return chatCall(openai.NewChatCompletions(t.Context(), openai.ChatModelConfig{APIKey: "test", HTTPClient: client, DefaultOptions: chat.Options{Model: "gpt-5"}}))
		}},
		{name: "openai-responses", retry: true, create: func(client *http.Client) boundaryCall {
			return chatCall(openai.NewResponses(t.Context(), openai.ChatModelConfig{APIKey: "test", HTTPClient: client, DefaultOptions: chat.Options{Model: "gpt-5"}}))
		}},
		{name: "anthropic-messages", retry: true, create: func(client *http.Client) boundaryCall {
			return chatCall(anthropic.NewMessages(t.Context(), anthropic.MessagesConfig{APIKey: "test", HTTPClient: client, DefaultOptions: chat.Options{Model: "claude-sonnet-4-6"}}))
		}},
		{name: "openai-input-token-count", retry: true, create: func(client *http.Client) boundaryCall {
			return countCall(openai.NewResponses(t.Context(), openai.ChatModelConfig{APIKey: "test", HTTPClient: client, DefaultOptions: chat.Options{Model: "gpt-5"}}))
		}},
		{name: "anthropic-input-token-count", retry: true, create: func(client *http.Client) boundaryCall {
			return countCall(anthropic.NewMessages(t.Context(), anthropic.MessagesConfig{APIKey: "test", HTTPClient: client, DefaultOptions: chat.Options{Model: "claude-sonnet-4-6"}}))
		}},
		{name: "bedrock-chat", retry: false, create: func(client *http.Client) boundaryCall {
			return chatCall(bedrock.NewChat(t.Context(), bedrock.ChatConfig{HTTPClient: client, DefaultOptions: chat.Options{Model: "amazon.nova-pro-v1:0"}, Region: "us-east-1", Credentials: &bedrock.Credentials{AccessKeyID: "test", SecretAccessKey: "test"}}))
		}},
		{name: "mistral-chat", retry: false, create: func(client *http.Client) boundaryCall {
			return chatCall(mistral.NewChat(t.Context(), mistral.ChatConfig{APIKey: "test", HTTPClient: client, DefaultOptions: chat.Options{Model: "mistral-large-latest"}}))
		}},
		{name: "ollama-chat", retry: false, create: func(client *http.Client) boundaryCall {
			return chatCall(ollama.NewChat(t.Context(), ollama.ChatConfig{HTTPClient: client, DefaultOptions: chat.Options{Model: "llama3.2"}}))
		}},
		{name: "openai-embedding", retry: true, create: func(client *http.Client) boundaryCall {
			return embeddingCall(openai.NewEmbeddingModel(t.Context(), openai.EmbeddingModelConfig{APIKey: "test", HTTPClient: client, DefaultOptions: embedding.Options{Model: "text-embedding-3-small"}}))
		}},
		{name: "mistral-embedding", retry: false, create: func(client *http.Client) boundaryCall {
			return embeddingCall(mistral.NewEmbeddingModel(t.Context(), mistral.EmbeddingModelConfig{APIKey: "test", HTTPClient: client, DefaultOptions: embedding.Options{Model: "mistral-embed"}}))
		}},
		{name: "ollama-embedding", retry: false, create: func(client *http.Client) boundaryCall {
			return embeddingCall(ollama.NewEmbeddingModel(t.Context(), ollama.EmbeddingModelConfig{HTTPClient: client, DefaultOptions: embedding.Options{Model: "nomic-embed-text"}}))
		}},
		{name: "jina-embedding", retry: false, create: func(client *http.Client) boundaryCall {
			return embeddingCall(jina.NewEmbeddingModel(t.Context(), jina.EmbeddingModelConfig{APIKey: "test", HTTPClient: client, DefaultOptions: embedding.Options{Model: "jina-embeddings-v3"}}))
		}},
		{name: "voyage-embedding", retry: false, create: func(client *http.Client) boundaryCall {
			return embeddingCall(voyage.NewEmbeddingModel(t.Context(), voyage.EmbeddingModelConfig{APIKey: "test", HTTPClient: client, DefaultOptions: embedding.Options{Model: "voyage-3"}}))
		}},
		{name: "nomic-embedding", retry: false, create: func(client *http.Client) boundaryCall {
			return embeddingCall(nomic.NewEmbeddingModel(t.Context(), nomic.EmbeddingModelConfig{APIKey: "test", HTTPClient: client, DefaultOptions: embedding.Options{Model: "nomic-embed-text-v1.5"}}))
		}},
		{name: "cohere-embedding", retry: false, create: func(client *http.Client) boundaryCall {
			return embeddingCall(cohere.NewEmbeddingModel(t.Context(), cohere.EmbeddingModelConfig{APIKey: "test", HTTPClient: client, DefaultOptions: cohereOptions}))
		}},
		{name: "bedrock-embedding", retry: false, create: func(client *http.Client) boundaryCall {
			return embeddingCall(bedrock.NewEmbeddingModel(t.Context(), bedrock.EmbeddingModelConfig{HTTPClient: client, DefaultOptions: embedding.Options{Model: "amazon.titan-embed-text-v2:0"}, Region: "us-east-1", Credentials: &bedrock.Credentials{AccessKeyID: "test", SecretAccessKey: "test"}}))
		}},
		{name: "cohere-rerank", retry: false, create: func(client *http.Client) boundaryCall {
			return rerankCall(cohere.NewRerankModel(t.Context(), cohere.RerankModelConfig{APIKey: "test", HTTPClient: client, DefaultOptions: rerank.Options{Model: "rerank-v3.5"}}))
		}},
		{name: "jina-rerank", retry: false, create: func(client *http.Client) boundaryCall {
			return rerankCall(jina.NewRerankModel(t.Context(), jina.RerankModelConfig{APIKey: "test", HTTPClient: client, DefaultOptions: rerank.Options{Model: "jina-reranker-v2-base-multilingual"}}))
		}},
		{name: "voyage-rerank", retry: false, create: func(client *http.Client) boundaryCall {
			return rerankCall(voyage.NewRerankModel(t.Context(), voyage.RerankModelConfig{APIKey: "test", HTTPClient: client, DefaultOptions: rerank.Options{Model: "rerank-2"}}))
		}},
		{name: "openai-moderation", retry: true, create: func(client *http.Client) boundaryCall {
			return moderationCall(openai.NewModerationModel(t.Context(), openai.ModerationModelConfig{APIKey: "test", HTTPClient: client, DefaultOptions: moderation.Options{Model: "omni-moderation-latest"}}))
		}},
		{name: "mistral-moderation", retry: false, create: func(client *http.Client) boundaryCall {
			return moderationCall(mistral.NewModerationModel(t.Context(), mistral.ModerationModelConfig{APIKey: "test", HTTPClient: client, DefaultOptions: moderation.Options{Model: "mistral-moderation-latest"}}))
		}},
		{name: "openai-transcription", retry: true, create: func(client *http.Client) boundaryCall {
			return transcribeCall(openai.NewTranscriptionModel(t.Context(), openai.TranscriptionModelConfig{APIKey: "test", HTTPClient: client, DefaultOptions: transcription.Options{Model: "whisper-1"}}))
		}},
		{name: "deepgram-transcription", retry: false, create: func(client *http.Client) boundaryCall {
			return transcribeCall(deepgram.NewTranscriptionModel(t.Context(), deepgram.TranscriptionModelConfig{APIKey: "test", HTTPClient: client, DefaultOptions: transcription.Options{Model: "nova-3"}}))
		}},
		{name: "elevenlabs-transcription", retry: false, create: func(client *http.Client) boundaryCall {
			return transcribeCall(elevenlabs.NewTranscriptionModel(t.Context(), elevenlabs.TranscriptionModelConfig{APIKey: "test", HTTPClient: client, DefaultOptions: transcription.Options{Model: "scribe_v1"}}))
		}},
		{name: "openai-audio-translation", retry: true, create: func(client *http.Client) boundaryCall {
			return transcribeCall(openaiprotocol.NewAudioTranslationModel(t.Context(), openaiprotocol.AudioTranslationModelConfig{Provider: openai.Provider, APIKey: "test", HTTPClient: client, DefaultOptions: transcription.Options{Model: "whisper-1"}}))
		}},
		{name: "openai-image", retry: true, create: func(client *http.Client) boundaryCall {
			return imageCall(openai.NewImageModel(t.Context(), openai.ImageModelConfig{APIKey: "test", HTTPClient: client, DefaultOptions: image.Options{Model: "gpt-image-1"}}))
		}},
		{name: "prodia-image", retry: false, create: func(client *http.Client) boundaryCall {
			return imageCall(prodia.NewImageModel(t.Context(), prodia.ImageModelConfig{APIKey: "test", HTTPClient: client, DefaultOptions: image.Options{Model: "inference.flux-2.dev.txt2img.v1"}}))
		}},
		{name: "openai-speech", retry: true, create: func(client *http.Client) boundaryCall {
			return speechCall(openaiprotocol.NewSpeechModel(t.Context(), openaiprotocol.SpeechModelConfig{Provider: openai.Provider, APIKey: "test", HTTPClient: client, DefaultOptions: speech.Options{Model: "gpt-4o-mini-tts", Voice: "alloy"}}))
		}},
		{name: "deepgram-speech", retry: false, create: func(client *http.Client) boundaryCall {
			return speechCall(deepgram.NewSpeechModel(t.Context(), deepgram.SpeechModelConfig{APIKey: "test", HTTPClient: client, DefaultOptions: speech.Options{Model: "aura-2-thalia-en", Voice: ""}}))
		}},
		{name: "elevenlabs-speech", retry: false, create: func(client *http.Client) boundaryCall {
			return speechCall(elevenlabs.NewSpeechModel(t.Context(), elevenlabs.SpeechModelConfig{APIKey: "test", HTTPClient: client, DefaultOptions: speech.Options{Model: "eleven_multilingual_v2", Voice: "voice"}}))
		}},
	}
}

func TestInvocationBoundaryOwnsExecutionEvidence(t *testing.T) {
	t.Setenv("AWS_MAX_ATTEMPTS", "1")
	for index, binding := range invocationBoundaryBindings(t) {
		t.Run(binding.name, func(t *testing.T) {
			for _, phase := range []struct {
				name    string
				invalid bool
				ended   bool
				offline bool
				status  int
				plain   bool
				want    invocation.FailureKind
			}{
				{name: "local admission", invalid: true, want: invocation.FailureNotExecuted},
				{name: "ended context", ended: true, want: invocation.FailureNotExecuted},
				{name: "no connection", offline: true, plain: true, want: invocation.FailureNotExecuted},
				{name: "transport failure", want: invocation.FailureUnknown},
				{name: "response body failure", status: http.StatusOK, want: invocation.FailureUnknown},
				{name: "ordinary body failure", status: http.StatusOK, plain: true, want: invocation.FailureUnknown},
				{name: "HTTP error body failure", status: http.StatusBadRequest, want: invocation.FailureFailed},
			} {
				t.Run(phase.name, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						binding := invocationBoundaryBindings(t)[index]
						attempts := 0
						sentinel := errors.New("nested operation refused")
						cause := error(&invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: httpguard.NewResponseError(http.StatusUnauthorized, http.Header{}, sentinel)})
						if phase.plain {
							sentinel = io.ErrUnexpectedEOF
							cause = sentinel
						}
						call := binding.create(&http.Client{Transport: invocationBoundaryTransport(func(request *http.Request) (*http.Response, error) {
							attempts++
							switch {
							case phase.offline:
								return refusedConnections(cause).RoundTrip(request)
							case phase.status == 0:
								return nil, cause
							}
							return &http.Response{StatusCode: phase.status, Header: http.Header{"Content-Type": {"application/json"}}, Body: invocationBoundaryBody{cause: cause}, Request: request}, nil
						})})
						ctx, cancel := context.WithCancel(t.Context())
						defer cancel()
						if phase.ended {
							cancel()
						}
						err := call(ctx, phase.invalid)
						if err == nil || invocation.ClassifyFailure(err) != phase.want || (attempts != 0) == (phase.invalid || phase.ended) {
							t.Fatalf("attempts=%d classification=%s error=%v; want %s", attempts, invocation.ClassifyFailure(err), err, phase.want)
						}
						switch refused, found := errors.AsType[*httpguard.ResponseError](err); {
						case phase.ended && !errors.Is(err, context.Canceled),
							phase.offline && !errors.Is(err, sentinel),
							phase.want == invocation.FailureUnknown && !phase.plain && !errors.Is(err, sentinel),
							phase.want == invocation.FailureFailed && (!found || refused.HTTPStatus() != phase.status):
							t.Fatalf("cause was lost: %v", err)
						}
					})
				})
			}
		})
	}
}

func TestSDKRetriesDecideTheFailureTogether(t *testing.T) {
	const lost, unconnected = 0, -1
	for _, test := range []struct {
		name     string
		statuses []int
		stop     bool
		want     invocation.FailureKind
		status   int
	}{
		{name: "refusal then no response", statuses: []int{http.StatusInternalServerError, lost, lost}, want: invocation.FailureUnknown},
		{name: "no response then refusal", statuses: []int{lost, http.StatusBadRequest}, want: invocation.FailureUnknown, status: http.StatusBadRequest},
		{name: "refusal then refusal", statuses: []int{http.StatusServiceUnavailable, http.StatusBadRequest}, want: invocation.FailureFailed, status: http.StatusBadRequest},
		{name: "refusal of every attempt", statuses: []int{http.StatusBadGateway, http.StatusBadGateway, http.StatusGatewayTimeout}, want: invocation.FailureFailed, status: http.StatusGatewayTimeout},
		{name: "refusal then the end of the context", statuses: []int{http.StatusTooManyRequests}, stop: true, want: invocation.FailureFailed, status: http.StatusTooManyRequests},
		{name: "no connection for any attempt", statuses: []int{unconnected, unconnected, unconnected}, want: invocation.FailureNotExecuted},
		{name: "no connection then refusal", statuses: []int{unconnected, http.StatusBadRequest}, want: invocation.FailureFailed, status: http.StatusBadRequest},
		{name: "refusal then no connection", statuses: []int{http.StatusServiceUnavailable, unconnected, unconnected}, want: invocation.FailureFailed, status: http.StatusServiceUnavailable},
		{name: "no response then no connection", statuses: []int{lost, unconnected, unconnected}, want: invocation.FailureUnknown},
	} {
		for index, binding := range invocationBoundaryBindings(t) {
			if !binding.retry {
				continue
			}
			t.Run(test.name+"/"+binding.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					binding := invocationBoundaryBindings(t)[index]
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					attempts := 0
					sentinel := errors.New("host refused the attempt")
					call := binding.create(&http.Client{Transport: invocationBoundaryTransport(func(request *http.Request) (*http.Response, error) {
						if attempts == len(test.statuses) {
							t.Errorf("attempt %d was not expected", attempts+1)
							return nil, sentinel
						}
						status := test.statuses[attempts]
						attempts++
						switch status {
						case lost:
							return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: sentinel}
						case unconnected:
							return refusedConnections(sentinel).RoundTrip(request)
						}
						if test.stop {
							time.AfterFunc(time.Millisecond, cancel)
						}
						return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"refused","type":"server_error"},"message":"refused"}`)), Request: request}, nil
					})})
					err := call(ctx, false)
					refused, found := errors.AsType[*httpguard.ResponseError](err)
					if attempts != len(test.statuses) || invocation.ClassifyFailure(err) != test.want || found != (test.status != 0) || found && refused.HTTPStatus() != test.status {
						t.Fatalf("attempts=%d classification=%s refusal=%v error=%v", attempts, invocation.ClassifyFailure(err), refused, err)
					}
					if test.stop && !errors.Is(err, context.Canceled) || !found && !errors.Is(err, sentinel) {
						t.Fatalf("cause was lost: %v", err)
					}
				})
			})
		}
	}
}

func TestSecondRequestOwnsEarlierExecution(t *testing.T) {
	t.Setenv("AWS_MAX_ATTEMPTS", "1")
	calls := make(map[string]func(context.Context, *http.Client) error)
	for _, modelID := range []string{"amazon.titan-embed-text-v1", "amazon.titan-embed-text-v2:0"} {
		calls[modelID] = func(ctx context.Context, client *http.Client) error {
			model, err := bedrock.NewEmbeddingModel(ctx, bedrock.EmbeddingModelConfig{
				Region: "us-east-1", HTTPClient: client, DefaultOptions: embedding.Options{Model: modelID},
				Credentials: &bedrock.Credentials{AccessKeyID: "test", SecretAccessKey: "test"},
			})
			if err != nil {
				return err
			}
			_, err = model.Call(ctx, &embedding.Request{Texts: []string{"first", "second"}})
			return err
		}
	}
	for _, provider := range modelOriginCalls() {
		if provider.name == "assemblyai" || provider.name == "gladia" {
			calls[provider.name] = func(ctx context.Context, client *http.Client) error {
				return provider.call(ctx, "https://api.scope.test", client)
			}
		}
	}
	const first = `{"embedding":[0.1,0.2],"inputTextTokenCount":3,"upload_url":"https://audio.test/input","audio_url":"https://audio.test/input"}`
	for name, call := range calls {
		for _, second := range []struct {
			name string
			want invocation.FailureKind
			sent int
		}{
			{name: "no response", want: invocation.FailureUnknown, sent: 2},
			{name: "refusal", want: invocation.FailureFailed, sent: 2},
			{name: "no connection", want: invocation.FailureFailed, sent: 2},
			{name: "ended context", want: invocation.FailureFailed, sent: 1},
		} {
			t.Run(name+"/"+second.name, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				sent := 0
				cause := errors.New("no response to the second request")
				err := call(ctx, &http.Client{Transport: invocationBoundaryTransport(func(request *http.Request) (*http.Response, error) {
					sent++
					response := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(first)), Request: request}
					switch {
					case second.name == "ended context":
						response.Body = endingBody{Reader: response.Body, end: cancel}
					case sent == 2 && second.name == "refusal":
						response.StatusCode = http.StatusBadRequest
					case sent == 2 && second.name == "no connection":
						return refusedConnections(cause).RoundTrip(request)
					case sent == 2:
						return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: cause}
					}
					return response, nil
				})})
				if sent != second.sent || invocation.ClassifyFailure(err) != second.want {
					t.Fatalf("sent=%d classification=%s error=%v", sent, invocation.ClassifyFailure(err), err)
				}
				if strings.HasPrefix(second.name, "no ") && !errors.Is(err, cause) || second.name == "ended context" && !errors.Is(err, context.Canceled) {
					t.Fatalf("cause was lost: %v", err)
				}
			})
		}
	}
}

func TestFailedUploadKeepsItsExecutionEvidence(t *testing.T) {
	uploads := map[string]invocation.FailureKind{
		"assemblyai": invocation.FailureFailed,
		"gladia":     invocation.FailureFailed,
		"revai":      invocation.FailureUnknown,
	}
	tested := 0
	for _, provider := range modelOriginCalls() {
		lost, uploading := uploads[provider.name]
		if !uploading {
			continue
		}
		tested++
		for _, upload := range []struct {
			name     string
			want     invocation.FailureKind
			attempts int
		}{
			{name: "ended context", want: invocation.FailureNotExecuted},
			{name: "no connection", want: invocation.FailureNotExecuted, attempts: 1},
			{name: "refusal", want: invocation.FailureFailed, attempts: 1},
			{name: "no response", want: lost, attempts: 1},
		} {
			t.Run(provider.name+"/"+upload.name, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				cause := errors.New("upload ended")
				if upload.name == "ended context" {
					cause = context.Canceled
					cancel()
				}
				attempts := 0
				err := provider.call(ctx, "https://api.scope.test", &http.Client{Transport: invocationBoundaryTransport(func(request *http.Request) (*http.Response, error) {
					attempts++
					switch upload.name {
					case "no connection":
						return refusedConnections(cause).RoundTrip(request)
					case "refusal":
						return &http.Response{StatusCode: http.StatusBadRequest, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{}`)), Request: request}, nil
					default:
						return nil, cause
					}
				})})
				if attempts != upload.attempts || invocation.ClassifyFailure(err) != upload.want {
					t.Fatalf("attempts=%d classification=%s error=%v", attempts, invocation.ClassifyFailure(err), err)
				}
				refused, found := errors.AsType[*httpguard.ResponseError](err)
				if found != (upload.name == "refusal") || found && refused.HTTPStatus() != http.StatusBadRequest || !found && !errors.Is(err, cause) {
					t.Fatalf("cause was lost: %v", err)
				}
			})
		}
	}
	if tested != len(uploads) {
		t.Fatalf("tested %d of %d uploading providers", tested, len(uploads))
	}
}

type endingBody struct {
	io.Reader
	end func()
}

func (e endingBody) Close() error {
	e.end()
	return nil
}

func TestBedrockEmbeddingAdmissionPrecedesEveryNativeInvocation(t *testing.T) {
	for _, test := range []struct {
		name, model string
		texts       []string
		native      bedrock.EmbeddingRequestOptions
	}{
		{name: "Titan input type", model: "amazon.titan-embed-text-v2:0", native: bedrock.EmbeddingRequestOptions{InputType: "search_document"}},
		{name: "Titan truncate", model: "amazon.titan-embed-text-v2:0", native: bedrock.EmbeddingRequestOptions{Truncate: "END"}},
		{name: "Titan invalid later text", model: "amazon.titan-embed-text-v2:0", texts: []string{"valid", string([]byte{0xff})}},
		{name: "Cohere normalize", model: "cohere.embed-v4:0", native: bedrock.EmbeddingRequestOptions{InputType: "search_document", Normalize: new(true)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			attempts := 0
			model, err := bedrock.NewEmbeddingModel(t.Context(), bedrock.EmbeddingModelConfig{Region: "us-east-1", Credentials: &bedrock.Credentials{AccessKeyID: "test", SecretAccessKey: "test"}, DefaultOptions: embedding.Options{Model: test.model}, HTTPClient: &http.Client{Transport: invocationBoundaryTransport(func(*http.Request) (*http.Response, error) {
				attempts++
				return nil, errors.New("unexpected provider request")
			})}})
			if err != nil {
				t.Fatal(err)
			}
			texts := test.texts
			if texts == nil {
				texts = []string{"first", "second"}
			}
			request := &embedding.Request{Texts: texts}
			if err = request.Options.Extensions.Set(bedrock.EmbeddingRequestExtensionKey, test.native); err != nil {
				t.Fatal(err)
			}
			response, err := model.Call(t.Context(), request)
			if response != nil || attempts != 0 || invocation.ClassifyFailure(err) != invocation.FailureNotExecuted {
				t.Fatalf("response=%v attempts=%d error=%v", response, attempts, err)
			}
		})
	}
}

func TestGeneratedChatTextCannotBorrowLaterReadFailureEvidence(t *testing.T) {
	for _, streaming := range []bool{false, true} {
		name := "Call"
		if streaming {
			name = "Stream"
		}
		t.Run(name, func(t *testing.T) {
			sentinel := errors.New("later body operation refused")
			client := &http.Client{Transport: invocationBoundaryTransport(func(request *http.Request) (*http.Response, error) {
				body := io.NopCloser(io.MultiReader(strings.NewReader("data: {\"id\":\"response\",\"model\":\"test-model\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"already generated\"}}]}\n\n"), invocationBoundaryBody{cause: &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: sentinel}}))
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: body, Request: request}, nil
			})}
			model, err := openai.NewChatCompletions(t.Context(), openai.ChatModelConfig{APIKey: "test", HTTPClient: client, DefaultOptions: chat.Options{Model: "test-model"}})
			if err != nil {
				t.Fatal(err)
			}
			request := &chat.Request{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("hello"))}}
			if !streaming {
				response, err := model.Call(t.Context(), request)
				if response != nil || invocation.ClassifyFailure(err) != invocation.FailureUnknown || !errors.Is(err, sentinel) {
					t.Fatalf("response=%v error=%v", response, err)
				}
				return
			}
			text := ""
			var failure error
			for delta, err := range model.Stream(t.Context(), request) {
				if err != nil {
					failure = err
					break
				}
				for _, part := range delta.Parts {
					text += part.Text
				}
			}
			if text != "already generated" || invocation.ClassifyFailure(failure) != invocation.FailureUnknown || !errors.Is(failure, sentinel) {
				t.Fatalf("text=%q error=%v", text, failure)
			}
		})
	}
}

func TestForeignMetadataOnlyAssistantCannotDisappearFromReplay(t *testing.T) {
	for _, binding := range []struct {
		name   string
		create func(*http.Client) (chat.Model, error)
	}{
		{"openai-chat-completions", func(client *http.Client) (chat.Model, error) {
			return openai.NewChatCompletions(t.Context(), openai.ChatModelConfig{APIKey: "test", HTTPClient: client, DefaultOptions: chat.Options{Model: "gpt-5"}})
		}},
		{"openai-responses", func(client *http.Client) (chat.Model, error) {
			return openai.NewResponses(t.Context(), openai.ChatModelConfig{APIKey: "test", HTTPClient: client, DefaultOptions: chat.Options{Model: "gpt-5"}})
		}},
		{"anthropic-messages", func(client *http.Client) (chat.Model, error) {
			return anthropic.NewMessages(t.Context(), anthropic.MessagesConfig{APIKey: "test", HTTPClient: client, DefaultOptions: chat.Options{Model: "claude-sonnet-4-6"}})
		}},
		{"bedrock-chat", func(client *http.Client) (chat.Model, error) {
			return bedrock.NewChat(t.Context(), bedrock.ChatConfig{HTTPClient: client, Region: "us-east-1", Credentials: &bedrock.Credentials{AccessKeyID: "test", SecretAccessKey: "test"}, DefaultOptions: chat.Options{Model: "amazon.nova-pro-v1:0"}})
		}},
		{"mistral-chat", func(client *http.Client) (chat.Model, error) {
			return mistral.NewChat(t.Context(), mistral.ChatConfig{APIKey: "test", HTTPClient: client, DefaultOptions: chat.Options{Model: "mistral-large-latest"}})
		}},
		{"ollama-chat", func(client *http.Client) (chat.Model, error) {
			return ollama.NewChat(t.Context(), ollama.ChatConfig{HTTPClient: client, DefaultOptions: chat.Options{Model: "llama3.2"}})
		}},
	} {
		t.Run(binding.name, func(t *testing.T) {
			attempts := 0
			model, err := binding.create(&http.Client{Transport: invocationBoundaryTransport(func(*http.Request) (*http.Response, error) {
				attempts++
				return nil, errors.New("unexpected provider request")
			})})
			if err != nil {
				t.Fatal(err)
			}
			assistant := chat.NewAssistantMessage()
			if err = assistant.Metadata.Set("foreign/native_replay", true); err != nil {
				t.Fatal(err)
			}
			request := &chat.Request{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("hello")), assistant}}
			if err = request.Validate(); err != nil {
				t.Fatalf("Core must admit provider-owned replay state: %v", err)
			}
			response, err := model.Call(t.Context(), request)
			if response != nil || invocation.ClassifyFailure(err) != invocation.FailureNotExecuted || attempts != 0 {
				t.Fatalf("response=%v error=%v attempts=%d", response, err, attempts)
			}
		})
	}
}
