package interaction

import (
	"errors"
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

// Delta is a [ModelResponseDelta] or a [ToolProgressDelta]. It shows progress
// and never establishes a result.
type Delta interface{ interactionDelta() }

type ModelResponseDelta struct {
	delta chat.ResponseDelta
}

func (ModelResponseDelta) interactionDelta() {}

func (m ModelResponseDelta) ResponseDelta() *chat.ResponseDelta {
	return m.delta.Clone()
}

type ToolProgressDelta struct {
	progress tool.Progress
}

func (ToolProgressDelta) interactionDelta() {}

func (t ToolProgressDelta) Progress() tool.Progress { return t.progress }

// ParseDelta decodes a Delta published by an interaction Effect. The payload of
// any other dispatcher is an error.
func ParseDelta(payload run.Payload) (Delta, error) {
	wire, err := payload.Decode[deltaWire]()
	if err != nil {
		return nil, fmt.Errorf("interaction: decode Delta: %w", err)
	}
	return wire.delta()
}

func encodeModelResponseDelta(delta *chat.ResponseDelta) (run.Payload, error) {
	if delta == nil {
		return run.Payload{}, errors.New("interaction: cannot encode a nil model response Delta")
	}
	payload, err := run.EncodePayload(deltaWire{ResponseDelta: delta})
	if err != nil {
		return run.Payload{}, fmt.Errorf("interaction: encode model response Delta: %w", err)
	}
	return payload, nil
}

func encodeToolProgressDelta(progress tool.Progress) (run.Payload, error) {
	payload, err := run.EncodePayload(deltaWire{Progress: &progress})
	if err != nil {
		return run.Payload{}, fmt.Errorf("interaction: encode tool progress Delta: %w", err)
	}
	return payload, nil
}

type deltaWire struct {
	ResponseDelta *chat.ResponseDelta `json:"response_delta,omitzero"`
	Progress      *tool.Progress      `json:"progress,omitzero"`
}

func (d deltaWire) delta() (Delta, error) {
	switch {
	case d.ResponseDelta != nil && d.Progress == nil:
		if err := d.ResponseDelta.Validate(); err != nil {
			return nil, fmt.Errorf("interaction: model response Delta: %w", err)
		}
		return ModelResponseDelta{delta: *d.ResponseDelta}, nil
	case d.Progress != nil && d.ResponseDelta == nil:
		if err := d.Progress.Validate(); err != nil {
			return nil, fmt.Errorf("interaction: tool progress Delta: %w", err)
		}
		return ToolProgressDelta{progress: *d.Progress}, nil
	default:
		return nil, errors.New("interaction: a Delta carries exactly one model response or tool progress")
	}
}
