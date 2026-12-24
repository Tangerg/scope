package vertexai

import (
	"context"
	"errors"
	"iter"

	"github.com/Tangerg/scope/core/speech"
	"github.com/Tangerg/scope/models/google/internal/protocol"
)

type SpeechModelConfig struct {
	Client           ClientConfig
	DefaultOptions   speech.Options
	MaxResponseBytes speech.AudioByteLimit
}

func (s SpeechModelConfig) Validate() error {
	return s.protocol().Validate()
}

func (s SpeechModelConfig) protocol() protocol.SpeechModelConfig {
	return protocol.SpeechModelConfig{
		Provider:         Provider,
		Client:           s.Client.protocol(),
		DefaultOptions:   s.DefaultOptions,
		MaxResponseBytes: s.MaxResponseBytes,
	}
}

var (
	_ speech.Model    = (*SpeechModel)(nil)
	_ speech.Streamer = (*SpeechModel)(nil)
)

type SpeechModel protocol.SpeechModel

func NewSpeechModel(ctx context.Context, config SpeechModelConfig) (*SpeechModel, error) {
	adapter, err := protocol.NewSpeechModel(ctx, config.protocol())
	if err != nil {
		return nil, err
	}
	return (*SpeechModel)(adapter), nil
}

func (s *SpeechModel) Call(ctx context.Context, req *speech.Request) (*speech.Response, error) {
	if s == nil {
		return nil, errors.New("vertexai: nil SpeechModel")
	}
	return (*protocol.SpeechModel)(s).Call(ctx, req)
}

func (s *SpeechModel) Stream(ctx context.Context, req *speech.Request) iter.Seq2[*speech.Response, error] {
	if s == nil {
		return func(yield func(*speech.Response, error) bool) { yield(nil, errors.New("vertexai: nil SpeechModel")) }
	}
	return (*protocol.SpeechModel)(s).Stream(ctx, req)
}
