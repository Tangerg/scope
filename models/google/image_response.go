package google

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"time"

	"github.com/Tangerg/scope/core/image"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/models/google/internal/protocol"
)

const (
	imageInteractionCompleted   = "completed"
	imageInteractionFailed      = "failed"
	imageInteractionCancelled   = "cancelled" //nolint:misspell // Google spells the status this way.
	imageInteractionIncomplete  = "incomplete"
	imageInteractionModelOutput = "model_output"
	imageContentHolder          = "content"
	imageSummaryHolder          = "summary"
)

type imageInteractionResponse struct {
	Status  string            `json:"status"`
	Created string            `json:"created"`
	Steps   []json.RawMessage `json:"steps"`
}

type imageInteractionStep struct {
	Type    string                     `json:"type"`
	Content []json.RawMessage          `json:"content"`
	Error   *imageInteractionStepError `json:"error,omitzero"`
}

type imageInteractionStepError struct {
	Code    int               `json:"code"`
	Message string            `json:"message"`
	Details []json.RawMessage `json:"details,omitempty"`
}

type imageInteractionOutput struct {
	Type       string `json:"type"`
	Data       []byte `json:"data,omitempty"`
	URI        string `json:"uri,omitempty"`
	MIMEType   string `json:"mime_type,omitempty"`
	Resolution string `json:"resolution,omitempty"`
}

func (i imageInteractionOutput) media() (*media.Media, error) {
	if i.MIMEType == "" {
		return nil, errors.New("image output has no MIME type")
	}
	switch {
	case len(i.Data) > 0 && i.URI == "":
		return media.NewBytes(i.MIMEType, i.Data)
	case len(i.Data) == 0 && i.URI != "":
		return media.NewURI(i.MIMEType, i.URI)
	case len(i.Data) == 0:
		return nil, errors.New("image output has neither inline data nor URI")
	default:
		return nil, errors.New("image output has both inline data and URI")
	}
}

func (i *imageInteractionResponse) response(document []byte) (*image.Response, error) {
	switch i.Status {
	case imageInteractionCompleted:
	case imageInteractionFailed, imageInteractionCancelled, imageInteractionIncomplete:
		return nil, &invocation.Failure{Kind: invocation.FailureFailed, Cause: fmt.Errorf("google: image: interaction is %s", i.Status)}
	default:
		return nil, fmt.Errorf("%w: google: Interactions status %q is not completed", image.ErrInvalidResponse, i.Status)
	}
	var outputs []*image.Output
	for stepIndex, rawStep := range i.Steps {
		var step imageInteractionStep
		if err := jsonv2.Unmarshal(rawStep, &step); err != nil {
			return nil, fmt.Errorf("%w: google: decode steps[%d]: %w", image.ErrInvalidResponse, stepIndex, err)
		}
		if step.Error != nil {
			return nil, &invocation.Failure{Kind: invocation.FailureFailed, Cause: fmt.Errorf("google: image: steps[%d] failed with code %d: %s", stepIndex, step.Error.Code, step.Error.Message)}
		}
		if step.Type != imageInteractionModelOutput {
			continue
		}
		for contentIndex, rawContent := range step.Content {
			var interactionOutput imageInteractionOutput
			if err := jsonv2.Unmarshal(rawContent, &interactionOutput); err != nil {
				return nil, fmt.Errorf("%w: google: decode steps[%d].content[%d]: %w", image.ErrInvalidResponse, stepIndex, contentIndex, err)
			}
			if interactionOutput.Type != imageInteractionType {
				continue
			}
			value, err := interactionOutput.media()
			if err != nil {
				return nil, fmt.Errorf("%w: google: steps[%d].content[%d]: %w", image.ErrInvalidResponse, stepIndex, contentIndex, err)
			}
			output, err := image.NewOutput(value, metadata.Map{})
			if err != nil {
				return nil, err
			}
			outputs = append(outputs, output)
		}
	}
	if len(outputs) == 0 {
		return nil, fmt.Errorf("%w: google: Interactions response has no model-output images", image.ErrInvalidResponse)
	}

	meta := &image.ResponseMetadata{}
	if i.Created != "" {
		created, err := time.Parse(time.RFC3339, i.Created)
		if err != nil {
			return nil, fmt.Errorf("%w: google: creation time %q: %w", image.ErrInvalidResponse, i.Created, err)
		}
		meta.CreatedAt = created.UTC()
	}
	native, err := protocol.WithoutInlineData(document, imageContentHolder, imageSummaryHolder)
	if err != nil {
		return nil, fmt.Errorf("%w: google: native response: %w", image.ErrInvalidResponse, err)
	}
	if err := meta.Extra.Set(ImageResponseExtensionKey, native); err != nil {
		return nil, err
	}
	return image.NewResponse(outputs, meta)
}
