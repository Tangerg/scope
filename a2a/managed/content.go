package managed

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
	"slices"

	sdka2a "github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/Tangerg/scope/a2a"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/media"
)

type contentPolicy struct {
	inputs, outputs []string
}

func newContentPolicy(card sdka2a.AgentCard) (contentPolicy, error) {
	policy := contentPolicy{inputs: slices.Clone(card.DefaultInputModes), outputs: slices.Clone(card.DefaultOutputModes)}
	if len(policy.inputs) == 0 {
		policy.inputs = []string{a2a.MediaTypePlainText, a2a.MediaTypeJSON}
	}
	if len(policy.outputs) == 0 {
		policy.outputs = []string{a2a.MediaTypeJSON}
	}
	for _, modes := range [][]string{policy.inputs, policy.outputs} {
		for _, mode := range modes {
			if mode != a2a.MediaTypePlainText && mode != a2a.MediaTypeJSON {
				return contentPolicy{}, sdka2a.ErrUnsupportedContentType
			}
		}
	}
	for _, skill := range card.Skills {
		if len(skill.InputModes) > 0 && !sameModes(skill.InputModes, policy.inputs) || len(skill.OutputModes) > 0 && !sameModes(skill.OutputModes, policy.outputs) {
			return contentPolicy{}, sdka2a.ErrUnsupportedContentType
		}
	}
	return policy, nil
}

func (c contentPolicy) prepare(request *sdka2a.SendMessageRequest) (run.Payload, error) {
	if request.Config != nil {
		if err := validateHistoryLength(request.Config.HistoryLength); err != nil {
			return run.Payload{}, err
		}
	}
	content, err := parseMessageContent(request.Message)
	if err != nil {
		return run.Payload{}, err
	}
	if request.Config != nil && request.Config.PushConfig != nil {
		return run.Payload{}, sdka2a.ErrPushNotificationNotSupported
	}
	if !slices.Contains(c.inputs, content.mediaType) {
		return run.Payload{}, sdka2a.ErrUnsupportedContentType
	}
	if request.Config != nil && len(request.Config.AcceptedOutputModes) > 0 {
		for _, mode := range c.outputs {
			if !slices.Contains(request.Config.AcceptedOutputModes, mode) {
				return run.Payload{}, sdka2a.ErrUnsupportedContentType
			}
		}
	}
	return content.payload, nil
}

type messageContent struct {
	payload   run.Payload
	mediaType string
}

// The SDK's generic Data decoder rounds numbers through float64.
func parseMessageContent(message *sdka2a.Message) (messageContent, error) {
	if message == nil || message.Role != sdka2a.MessageRoleUser || len(message.Parts) != 1 || message.Parts[0] == nil {
		return messageContent{}, sdka2a.ErrUnsupportedContentType
	}
	part := message.Parts[0]
	if part.Filename != "" || len(part.Metadata) > 0 {
		return messageContent{}, sdka2a.ErrUnsupportedContentType
	}
	var kind media.Type
	if part.MediaType != "" {
		var err error
		kind, err = media.ParseType(part.MediaType)
		if err != nil {
			return messageContent{}, sdka2a.ErrUnsupportedContentType
		}
	}
	var raw []byte
	switch value := part.Content.(type) {
	case sdka2a.Text:
		switch kind {
		case "", a2a.MediaTypePlainText:
			payload, err := run.EncodePayload(string(value))
			return messageContent{payload: payload, mediaType: a2a.MediaTypePlainText}, err
		case a2a.MediaTypeJSON:
			raw = []byte(value)
		default:
			return messageContent{}, sdka2a.ErrUnsupportedContentType
		}
	case sdka2a.Raw:
		if kind != a2a.MediaTypeJSON {
			return messageContent{}, sdka2a.ErrUnsupportedContentType
		}
		raw = []byte(value)
	case sdka2a.Data:
		if kind != "" && kind != a2a.MediaTypeJSON || !exactData(value.Value) {
			return messageContent{}, sdka2a.ErrUnsupportedContentType
		}
		payload, err := run.EncodePayload(value.Value)
		return messageContent{payload: payload, mediaType: a2a.MediaTypeJSON}, err
	default:
		return messageContent{}, sdka2a.ErrUnsupportedContentType
	}
	payload, err := run.ParsePayload(raw)
	if err != nil {
		return messageContent{}, fmt.Errorf("%w: malformed JSON part", sdka2a.ErrInvalidParams)
	}
	return messageContent{payload: payload, mediaType: a2a.MediaTypeJSON}, nil
}

func exactData(value any) bool {
	switch v := value.(type) {
	case nil, bool, string, json.Number:
		return true
	case []any:
		for _, item := range v {
			if !exactData(item) {
				return false
			}
		}
		return true
	case map[string]any:
		for _, item := range v {
			if !exactData(item) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func (c contentPolicy) part(raw json.RawMessage) *sdka2a.Part {
	var text *string
	if slices.Contains(c.outputs, a2a.MediaTypePlainText) && jsonv2.Unmarshal(raw, &text) == nil && text != nil {
		part := sdka2a.NewTextPart(*text)
		part.MediaType = a2a.MediaTypePlainText
		return part
	}
	part := sdka2a.NewTextPart(string(raw))
	part.MediaType = a2a.MediaTypePlainText
	if slices.Contains(c.outputs, a2a.MediaTypeJSON) {
		part.MediaType = a2a.MediaTypeJSON
	}
	return part
}

func sameModes(a, b []string) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

func validateHistoryLength(length *int) error {
	if length == nil || *length == 0 {
		return nil
	}
	if *length < 0 {
		return sdka2a.ErrInvalidParams
	}
	return sdka2a.ErrUnsupportedOperation
}
