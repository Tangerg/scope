package protocol

import (
	"errors"
	"fmt"
	"mime"

	"google.golang.org/genai"

	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/speech"
)

var errNoAudio = errors.New("google: tts chunk has no audio inline-data parts")

type speechAudioFormat string

func (s *speechAudioFormat) accept(value string) error {
	mediaType, parameters, err := mime.ParseMediaType(value)
	if err != nil || media.Type(mediaType).TopLevel() != media.TopLevelAudio {
		return fmt.Errorf("google: %w: invalid speech MIME type %q", speech.ErrInvalidResponse, value)
	}
	canonical := speechAudioFormat(mime.FormatMediaType(mediaType, parameters))
	if *s != "" && *s != canonical {
		return fmt.Errorf("google: %w: speech format changed from %q to %q", speech.ErrInvalidResponse, *s, canonical)
	}
	*s = canonical
	return nil
}

func (s *speechAudioFormat) output(apiResp *genai.GenerateContentResponse, maxAudioBytes int64) (*speech.Output, error) {
	if apiResp == nil || len(apiResp.Candidates) == 0 {
		return nil, errNoAudio
	}

	if apiResp.Candidates[0] == nil {
		return nil, errors.New("google: speech: null candidate")
	}
	if apiResp.Candidates[0].Content == nil {
		return nil, errNoAudio
	}

	response, err := speech.Collect(func(yield func(*speech.Response, error) bool) {
		received := false
		for index, part := range apiResp.Candidates[0].Content.Parts {
			if err := validateGenerationPart(part); err != nil {
				yield(nil, fmt.Errorf("google: speech: %w: content.parts[%d]: %w", speech.ErrInvalidResponse, index, err))
				return
			}
			if part.InlineData == nil || len(part.InlineData.Data) == 0 {
				continue
			}
			if err := s.accept(part.InlineData.MIMEType); err != nil {
				yield(nil, err)
				return
			}
			received = true
			if !yield(&speech.Response{Output: &speech.Output{MIME: string(*s), Audio: part.InlineData.Data}}, nil) {
				return
			}
		}
		if !received {
			yield(nil, errNoAudio)
		}
	}, maxAudioBytes)
	if err != nil {
		return nil, err
	}

	return response.Output, nil
}
