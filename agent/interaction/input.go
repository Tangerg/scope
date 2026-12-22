package interaction

import (
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

// Input excludes executable Tools: the Program fixes their ToolSet authority.
type Input struct {
	Messages []chat.Message `json:"messages"`

	Options chat.Options `json:"options,omitzero"`
}

func decodeInput(payload run.Payload) (Input, error) {
	input, err := payload.Decode[Input]()
	if err != nil {
		return Input{}, fmt.Errorf("%w: decode: %w", ErrInvalidInput, err)
	}
	return input, nil
}

func (i Input) Validate() error {
	if err := i.view().Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidInput, err)
	}
	return nil
}

// The caller must clone this borrowed request before handing it to a callback.
func (i Input) view() *chat.Request {
	return &chat.Request{Messages: i.Messages, Options: i.Options}
}
