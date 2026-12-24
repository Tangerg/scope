package protocol

import (
	"errors"
	"fmt"
	"io"

	"google.golang.org/genai"

	"github.com/Tangerg/scope/core/speech"
)

type speechStream struct {
	model      *SpeechModel
	pending    *speech.Response
	format     speechAudioFormat
	generation generationStream
}

func (s *speechStream) accept(chunk *genai.GenerateContentResponse) (*speech.Response, error) {
	next, err := s.generation.advance(chunk)
	if err != nil {
		return nil, fmt.Errorf("google: speech: %w", GenerationFailure(speech.ErrInvalidResponse, err))
	}
	var released *speech.Response
	audio, err := s.format.output(chunk, maxGenerationEventBytes)
	switch {
	case err == nil:
		released, s.pending = s.pending, &speech.Response{Output: audio}
	case !errors.Is(err, errNoAudio):
		return nil, err
	}
	if len(chunk.Candidates) > 0 && chunk.Candidates[0].FinishReason != "" {
		if err = validateProtocolCompletion(chunk); err != nil {
			return released, fmt.Errorf("google: speech: %w", GenerationFailure(speech.ErrInvalidResponse, err))
		}
	}
	s.generation = next
	if s.pending == nil {
		return released, nil
	}
	s.pending.Metadata, err = s.model.responseMetadata(chunk, s.generation.modelVersion)
	return released, err
}

func (s *speechStream) finish() (*speech.Response, error) {
	if !s.generation.finished() {
		return nil, fmt.Errorf("google: speech stream: %w", io.ErrUnexpectedEOF)
	}
	if s.pending == nil {
		return nil, fmt.Errorf("google: %w: speech stream returned no audio", speech.ErrInvalidResponse)
	}
	return s.pending, nil
}
