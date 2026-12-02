package speech

import (
	jsonv2 "encoding/json/v2"
	"fmt"
	"slices"
	"time"

	"github.com/Tangerg/scope/core/internal/modelid"
	"github.com/Tangerg/scope/core/internal/wirejson"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/timestamp"
)

// Output is one chunk of generated audio. For synchronous calls the
// chunk is the entire audio; for streaming calls Audio is whatever
// segment the provider just produced.
type Output struct {
	// MIME is the media type the provider declared for Audio. It is the only
	// provider-neutral statement of the encoding: Options.OutputFormat is
	// provider vocabulary and may be empty to select the provider default.
	MIME string `json:"mime"`

	Audio []byte `json:"audio,omitzero"`

	Metadata metadata.Map `json:"metadata,omitzero"`
}

// NewOutput validates and snapshots one provider result before it enters a Response.
func NewOutput(mimeType string, audio []byte, outputMetadata metadata.Map) (*Output, error) {
	output := &Output{MIME: mimeType, Audio: slices.Clone(audio), Metadata: outputMetadata.Clone()}
	if err := output.Validate(); err != nil {
		return nil, fmt.Errorf("speech: create output: %w", err)
	}
	return output, nil
}

func (o *Output) Validate() error {
	if o == nil {
		return fmt.Errorf("%w: output must not be nil", ErrInvalidResponse)
	}
	if len(o.Audio) == 0 {
		return fmt.Errorf("%w: audio must not be empty", ErrInvalidResponse)
	}
	if mediaType, err := media.ParseType(o.MIME); err != nil || mediaType.TopLevel() != media.TopLevelAudio {
		return fmt.Errorf("%w: %q is not an audio media type", ErrInvalidResponse, o.MIME)
	}
	if err := o.Metadata.Validate(); err != nil {
		return fmt.Errorf("%w: output metadata: %w", ErrInvalidResponse, err)
	}
	return nil
}

func (o Output) MarshalJSON() ([]byte, error) {
	if err := (&o).Validate(); err != nil {
		return nil, err
	}
	return jsonv2.Marshal(wireOutput(o))
}

func (o *Output) UnmarshalJSON(data []byte) error {
	return wirejson.Decode(data, (*wireOutput)(o), ErrInvalidResponse, "output", func(candidate *wireOutput) error {
		return (*Output)(candidate).Validate()
	})
}

type ResponseMetadata struct {
	Model string `json:"model"`

	CreatedAt time.Time `json:"created_at,omitzero"`

	Extra metadata.Map `json:"extra,omitzero"`
}

func (r *ResponseMetadata) validate() error {
	if r == nil {
		return nil
	}
	if err := modelid.Validate(r.Model); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidResponse, err)
	}
	if err := timestamp.Validate(r.CreatedAt); err != nil {
		return fmt.Errorf("%w: response metadata created_at: %w", ErrInvalidResponse, err)
	}
	if err := r.Extra.Validate(); err != nil {
		return fmt.Errorf("%w: response metadata: %w", ErrInvalidResponse, err)
	}
	return nil
}

func (r ResponseMetadata) MarshalJSON() ([]byte, error) {
	if err := (&r).validate(); err != nil {
		return nil, err
	}
	return jsonv2.Marshal(wireResponseMetadata(r))
}

func (r *ResponseMetadata) UnmarshalJSON(data []byte) error {
	return wirejson.Decode(data, (*wireResponseMetadata)(r), ErrInvalidResponse, "response metadata", func(candidate *wireResponseMetadata) error {
		return (*ResponseMetadata)(candidate).validate()
	})
}

// Response is one TTS call's audio output plus shared metadata. For
// synchronous calls Output holds the entire audio; for streaming calls
// each chunk yields a Response with the just-produced segment in Output.
type Response struct {
	Output *Output `json:"output,omitzero"`

	Metadata *ResponseMetadata `json:"metadata,omitzero"`
}

func NewResponse(output *Output, responseMetadata *ResponseMetadata) (*Response, error) {
	response := &Response{Output: output, Metadata: responseMetadata}
	if err := response.Validate(); err != nil {
		return nil, fmt.Errorf("speech: create response: %w", err)
	}
	return response, nil
}

func (r *Response) Validate() error {
	if r == nil {
		return fmt.Errorf("%w: nil response", ErrInvalidResponse)
	}
	if err := r.Output.Validate(); err != nil {
		return fmt.Errorf("%w: output: %w", ErrInvalidResponse, err)
	}
	if err := r.Metadata.validate(); err != nil {
		return fmt.Errorf("%w: metadata: %w", ErrInvalidResponse, err)
	}
	return nil
}

func (r Response) MarshalJSON() ([]byte, error) {
	if err := (&r).Validate(); err != nil {
		return nil, err
	}
	return jsonv2.Marshal(wireResponse(r))
}

func (r *Response) UnmarshalJSON(data []byte) error {
	return wirejson.Decode(data, (*wireResponse)(r), ErrInvalidResponse, "response", func(candidate *wireResponse) error {
		return (*Response)(candidate).Validate()
	})
}

type wireOutput Output

func (Output) JSONSchemaModel() any { return wireOutput{} }

type wireResponseMetadata ResponseMetadata

func (ResponseMetadata) JSONSchemaModel() any { return wireResponseMetadata{} }

type wireResponse Response

func (Response) JSONSchemaModel() any { return wireResponse{} }
