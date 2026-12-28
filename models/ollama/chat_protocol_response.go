package ollama

import (
	jsonv2 "encoding/json/v2"
	"fmt"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/media"
)

const (
	nativeDoneReasonStop   = "stop"
	nativeDoneReasonLength = "length"
)

const (
	// ResponseExtensionKey holds the response, or the chunk of a stream, as
	// received.
	ResponseExtensionKey = Provider + "/response"
)

type protocolResponseMapper struct {
	model        string
	parts        protocolStreamParts
	hasToolCalls bool
	finished     bool
}

type protocolStreamParts struct {
	count    int
	thinking *int
	content  *int
}

func (p *protocolStreamParts) open() int {
	index := p.count
	p.count++
	return index
}

func (p *protocolStreamParts) field(kind chat.PartKind) int {
	slot := &p.content
	if kind == chat.PartReasoning {
		slot = &p.thinking
	}
	if *slot == nil {
		*slot = new(p.open())
	}
	return **slot
}

func newProtocolResponseMapper() *protocolResponseMapper {
	return new(protocolResponseMapper)
}

func (p *protocolResponseMapper) mapDelta(requestModel string, response nativeChatResponse) (*chat.ResponseDelta, error) {
	if p.finished {
		return nil, fmt.Errorf("%w: ollama: stream: response after done", chat.ErrInvalidResponse)
	}
	if response.Model != "" {
		if p.model != "" && response.Model != p.model {
			return nil, fmt.Errorf("%w: ollama: stream: model changed from %q to %q", chat.ErrInvalidResponse, p.model, response.Model)
		}
		p.model = response.Model
	}
	model := p.model
	if model == "" {
		model = requestModel
	}
	metadata, err := response.metadata(model)
	if err != nil {
		return nil, err
	}
	mapped := &chat.ResponseDelta{Metadata: metadata}
	parts, err := p.mapParts(response.Message)
	if err != nil {
		return nil, err
	}
	for index := range parts {
		part := parts[index]
		var delta chat.PartDelta
		switch part.Kind {
		case chat.PartText:
			delta = chat.NewTextDelta(part.Text)
			delta.Index = p.parts.field(part.Kind)
		case chat.PartMedia:
			delta = chat.NewMediaDelta(part.Media)
			delta.Index = p.parts.open()
		case chat.PartReasoning:
			delta = chat.NewReasoningDelta(part.Text, part.ReasoningState)
			delta.Index = p.parts.field(part.Kind)
		case chat.PartToolCall:
			delta = chat.NewToolCallDelta(chat.ToolCallDelta{
				ID: part.ToolCall.ID, Name: part.ToolCall.Name, Arguments: part.ToolCall.Arguments,
			})
			delta.Index = p.parts.open()
		default:
			return nil, fmt.Errorf("ollama: unsupported stream part %q", part.Kind)
		}
		mapped.Parts = append(mapped.Parts, delta)
	}
	if response.Done {
		mapped.FinishReason = normalizeProtocolDoneReason(response.DoneReason, p.hasToolCalls)
		mapped.Metadata.NativeFinishReason = response.DoneReason
	}
	if err := mapped.Validate(); err != nil {
		return nil, fmt.Errorf("ollama: mapped response delta: %w", err)
	}
	if response.Done {
		p.finished = true
	}
	return mapped, nil
}

func (p *protocolResponseMapper) mapParts(message nativeMessage) ([]chat.Part, error) {
	var parts []chat.Part
	if message.Thinking != "" {
		parts = append(parts, chat.NewReasoningPart(message.Thinking, nil))
	}
	if message.Content != "" {
		parts = append(parts, chat.NewTextPart(message.Content))
	}
	for index := range message.Images {
		image, err := media.NewBytes("image/*", message.Images[index])
		if err != nil {
			return nil, fmt.Errorf("%w: ollama: message.images[%d]: %w", chat.ErrInvalidResponse, index, err)
		}
		parts = append(parts, chat.NewMediaPart(image))
	}
	for i := range message.ToolCalls {
		toolCall := message.ToolCalls[i]
		if toolCall.Function.Name == "" {
			return nil, fmt.Errorf("%w: ollama: message.tool_calls[%d] requires a function name", chat.ErrInvalidResponse, i)
		}
		if len(toolCall.Function.Arguments.raw) == 0 {
			return nil, fmt.Errorf("%w: ollama: message.tool_calls[%d] requires arguments", chat.ErrInvalidResponse, i)
		}
		arguments, err := jsonv2.Marshal(toolCall.Function.Arguments)
		if err != nil {
			return nil, fmt.Errorf("ollama: message.tool_calls[%d].arguments: %w", i, err)
		}
		id := toolCall.ID
		if id == "" {
			if toolCall.Function.Index == nil || *toolCall.Function.Index < 0 {
				return nil, fmt.Errorf("%w: ollama: message.tool_calls[%d] requires a nonnegative function index when no call id is reported", chat.ErrInvalidResponse, i)
			}
			id = fmt.Sprintf("%s%d", protocolGeneratedToolPrefix, *toolCall.Function.Index)
		}
		parts = append(parts, chat.NewToolCallPart(chat.ToolCall{
			ID:        id,
			Name:      toolCall.Function.Name,
			Arguments: string(arguments),
		}))
		p.hasToolCalls = true
	}
	return parts, nil
}

func normalizeProtocolDoneReason(reason string, hasToolCalls bool) chat.FinishReason {
	switch reason {
	case "", nativeDoneReasonStop:
		if hasToolCalls {
			return chat.FinishReasonToolCalls
		}
		return chat.FinishReasonStop
	case nativeDoneReasonLength:
		return chat.FinishReasonLength
	default:
		return chat.FinishReasonOther
	}
}
