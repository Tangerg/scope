package google

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"iter"
	"net/http"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/speech"
	"github.com/Tangerg/scope/core/transcription"
	"github.com/Tangerg/scope/models/google/internal/protocol"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

const (
	Provider       = protocol.GoogleProvider
	DefaultBaseURL = protocol.DefaultBaseURL
	BaseURLOpenAI  = "https://generativelanguage.googleapis.com/v1beta/openai"

	// RequestExtensionKey holds fields of genai.GenerateContentConfig that Core
	// does not have, under the JSON names of the SDK. Code execution is an
	// error, and httpOptions takes only headers and a timeout in nanoseconds.
	// The keys for speech and transcription hold the same.
	RequestExtensionKey = protocol.RequestExtensionKey
	// ResponseExtensionKey holds the response, or the chunk of a stream, as
	// received but without inline media. The keys for speech and transcription
	// hold the same.
	ResponseExtensionKey = protocol.ResponseExtensionKey

	SpeechRequestExtensionKey         = protocol.SpeechRequestExtensionKey
	SpeechResponseExtensionKey        = protocol.SpeechResponseExtensionKey
	TranscriptionRequestExtensionKey  = protocol.TranscriptionRequestExtensionKey
	TranscriptionResponseExtensionKey = protocol.TranscriptionResponseExtensionKey
	// EmbeddingRequestExtensionKey holds taskType and title of
	// genai.EmbedContentConfig. The other fields need Vertex AI.
	EmbeddingRequestExtensionKey = protocol.EmbeddingRequestExtensionKey

	OpenAIRequestExtensionKey     = Provider + openaiprotocol.CompatibleRequestExtensionSuffix
	OpenAIStreamChunkExtensionKey = Provider + openaiprotocol.CompatibleStreamExtensionSuffix

	ModelGemini4Carbon     = protocol.ModelGemini4Carbon
	ModelGemini4Neon       = protocol.ModelGemini4Neon
	ModelGeminiHelium      = protocol.ModelGeminiHelium
	ModelGemini38Flash     = protocol.ModelGemini38Flash
	ModelGemini36Flash     = protocol.ModelGemini36Flash
	ModelGemini35FlashLite = protocol.ModelGemini35FlashLite

	ModelGemini38FlashTTS     = protocol.ModelGemini38FlashTTS
	ModelGemini38FlashLiteTTS = protocol.ModelGemini38FlashLiteTTS

	ModelGeminiTranscribe1 = protocol.ModelGeminiTranscribe1

	ModelGeminiNanoBanana3      = protocol.ModelGeminiNanoBanana3
	ModelGeminiNanoBanana21     = protocol.ModelGeminiNanoBanana21
	ModelGemini3ProImage        = protocol.ModelGemini3ProImage
	ModelGemini31FlashLiteImage = protocol.ModelGemini31FlashLiteImage

	ModelGeminiEmbedding2 = protocol.ModelGeminiEmbedding2
)

func protocolClient(apiKey, baseURL string, httpClient *http.Client) protocol.ClientConfig {
	return protocol.ClientConfig{APIKey: apiKey, BaseURL: cmp.Or(baseURL, DefaultBaseURL), HTTPClient: httpClient}
}

type ChatConfig struct {
	APIKey         string
	DefaultOptions corechat.Options
	BaseURL        string
	HTTPClient     *http.Client
}

func (c ChatConfig) Validate() error { return c.protocol().Validate() }

func (c ChatConfig) protocol() protocol.ChatConfig {
	return protocol.ChatConfig{
		Provider: Provider, Client: protocolClient(c.APIKey, c.BaseURL, c.HTTPClient), DefaultOptions: c.DefaultOptions,
	}
}

type Chat struct{ protocol *protocol.Chat }

func NewChat(ctx context.Context, config ChatConfig) (*Chat, error) {
	model, err := protocol.NewChat(ctx, config.protocol())
	if err != nil {
		return nil, err
	}
	return &Chat{protocol: model}, nil
}

func (c *Chat) Call(ctx context.Context, req *corechat.Request) (*corechat.Response, error) {
	if c == nil || c.protocol == nil {
		return nil, errors.New("google: nil Chat")
	}
	return c.protocol.Call(ctx, req)
}

func (c *Chat) Stream(ctx context.Context, req *corechat.Request) iter.Seq2[*corechat.ResponseDelta, error] {
	if c == nil || c.protocol == nil {
		return func(yield func(*corechat.ResponseDelta, error) bool) { yield(nil, errors.New("google: nil Chat")) }
	}
	return c.protocol.Stream(ctx, req)
}

type ChatCompletionsConfig struct {
	APIKey         string
	DefaultOptions corechat.Options
	BaseURL        string
	HTTPClient     *http.Client
	MaxRetries     *int
}

func (c ChatCompletionsConfig) protocol() openaiprotocol.ChatModelConfig {
	return openaiprotocol.ChatModelConfig{APIKey: c.APIKey, BaseURL: cmp.Or(c.BaseURL, BaseURLOpenAI), HTTPClient: c.HTTPClient, DefaultOptions: c.DefaultOptions, MaxRetries: c.MaxRetries}
}

func (c ChatCompletionsConfig) Validate() error {
	if err := c.protocol().Validate(); err != nil {
		return fmt.Errorf("google: %w", err)
	}
	return nil
}

func NewChatCompletions(ctx context.Context, config ChatCompletionsConfig) (*corechat.StreamModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	protocol, err := openaiprotocol.NewChatCompletions(ctx,
		config.protocol(),
		openaiprotocol.DialectConfig{Provider: Provider, TokenLimitField: openaiprotocol.TokenLimitMaxTokens, RequestStreamUsage: true},
	)
	if err != nil {
		return nil, err
	}
	return corechat.NewStreamModel(protocol)
}

type EmbeddingModelConfig struct {
	APIKey         string
	DefaultOptions embedding.Options
	BaseURL        string
	HTTPClient     *http.Client
}

func (e EmbeddingModelConfig) Validate() error { return e.protocol().Validate() }

func (e EmbeddingModelConfig) protocol() protocol.EmbeddingModelConfig {
	return protocol.EmbeddingModelConfig{
		Provider: Provider, Client: protocolClient(e.APIKey, e.BaseURL, e.HTTPClient), DefaultOptions: e.DefaultOptions,
	}
}

type EmbeddingModel struct {
	protocol *protocol.EmbeddingModel
}

func NewEmbeddingModel(ctx context.Context, config EmbeddingModelConfig) (*EmbeddingModel, error) {
	model, err := protocol.NewEmbeddingModel(ctx, config.protocol())
	if err != nil {
		return nil, err
	}
	return &EmbeddingModel{protocol: model}, nil
}

func (e *EmbeddingModel) Call(ctx context.Context, req *embedding.Request) (*embedding.Response, error) {
	if e == nil || e.protocol == nil {
		return nil, errors.New("google: nil EmbeddingModel")
	}
	return e.protocol.Call(ctx, req)
}

type SpeechModelConfig struct {
	APIKey           string
	DefaultOptions   speech.Options
	BaseURL          string
	HTTPClient       *http.Client
	MaxResponseBytes speech.AudioByteLimit
}

func (s SpeechModelConfig) Validate() error { return s.protocol().Validate() }

func (s SpeechModelConfig) protocol() protocol.SpeechModelConfig {
	return protocol.SpeechModelConfig{
		Provider: Provider, Client: protocolClient(s.APIKey, s.BaseURL, s.HTTPClient), DefaultOptions: s.DefaultOptions,
		MaxResponseBytes: s.MaxResponseBytes,
	}
}

// SpeechModel synthesizes speech. Gemini 3.8 answers Call with a WAV file and
// Stream with PCM that has no container, so read the format from
// [speech.Output].MIME. A speed or an output format is an error. The audio
// limit of [SpeechModelConfig] applies to Call, not to Stream.
type SpeechModel struct{ protocol *protocol.SpeechModel }

func NewSpeechModel(ctx context.Context, config SpeechModelConfig) (*SpeechModel, error) {
	model, err := protocol.NewSpeechModel(ctx, config.protocol())
	if err != nil {
		return nil, err
	}
	return &SpeechModel{protocol: model}, nil
}

func (s *SpeechModel) Call(ctx context.Context, req *speech.Request) (*speech.Response, error) {
	if s == nil || s.protocol == nil {
		return nil, errors.New("google: nil SpeechModel")
	}
	return s.protocol.Call(ctx, req)
}

func (s *SpeechModel) Stream(ctx context.Context, req *speech.Request) iter.Seq2[*speech.Response, error] {
	if s == nil || s.protocol == nil {
		return func(yield func(*speech.Response, error) bool) { yield(nil, errors.New("google: nil SpeechModel")) }
	}
	return s.protocol.Stream(ctx, req)
}

type TranscriptionModelConfig struct {
	APIKey         string
	DefaultOptions transcription.Options
	BaseURL        string
	HTTPClient     *http.Client
}

func (t TranscriptionModelConfig) Validate() error { return t.protocol().Validate() }

func (t TranscriptionModelConfig) protocol() protocol.TranscriptionModelConfig {
	return protocol.TranscriptionModelConfig{
		Provider: Provider, Client: protocolClient(t.APIKey, t.BaseURL, t.HTTPClient), DefaultOptions: t.DefaultOptions,
	}
}

// TranscriptionModel sends the audio alone, which is all that the transcription
// models of Gemini take. A general model needs the instruction to transcribe in
// systemInstruction of [TranscriptionRequestExtensionKey].
type TranscriptionModel struct {
	protocol *protocol.TranscriptionModel
}

func NewTranscriptionModel(ctx context.Context, config TranscriptionModelConfig) (*TranscriptionModel, error) {
	model, err := protocol.NewTranscriptionModel(ctx, config.protocol())
	if err != nil {
		return nil, err
	}
	return &TranscriptionModel{protocol: model}, nil
}

func (t *TranscriptionModel) Call(ctx context.Context, req *transcription.Request) (*transcription.Response, error) {
	if t == nil || t.protocol == nil {
		return nil, errors.New("google: nil TranscriptionModel")
	}
	return t.protocol.Call(ctx, req)
}

type TextCounterConfig struct {
	APIKey     string
	Model      string
	BaseURL    string
	HTTPClient *http.Client
}

func (t TextCounterConfig) Validate() error { return t.protocol().Validate() }

func (t TextCounterConfig) protocol() protocol.TextCounterConfig {
	return protocol.TextCounterConfig{
		Client: protocolClient(t.APIKey, t.BaseURL, t.HTTPClient), Model: t.Model,
	}
}

// TextCounter counts a text as one user message with the countTokens API.
type TextCounter struct{ protocol *protocol.TextCounter }

func NewTextCounter(ctx context.Context, config TextCounterConfig) (*TextCounter, error) {
	counter, err := protocol.NewTextCounter(ctx, config.protocol())
	if err != nil {
		return nil, err
	}
	return &TextCounter{protocol: counter}, nil
}

func (t *TextCounter) CountText(ctx context.Context, value string) (int, error) {
	if t == nil || t.protocol == nil {
		return 0, errors.New("google: nil TextCounter")
	}
	return t.protocol.CountText(ctx, value)
}
