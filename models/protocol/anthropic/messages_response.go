package anthropic

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"

	sdkanthropic "github.com/anthropics/anthropic-sdk-go/v2"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/content"
)

const (
	// StreamEventExtensionKey holds the events of a stream as received.
	StreamEventExtensionKey = Provider + "/stream_event"

	protocolBlockText    = "text"
	protocolBlockToolUse = "tool_use"
)

func mapProtocolContent(blocks []sdkanthropic.ContentBlockUnion, provider string, documents protocolDocumentSources) ([]chat.Part, error) {
	parts := make([]chat.Part, 0, len(blocks))
	for i := range blocks {
		block := blocks[i]
		switch block.Type {
		case protocolBlockText:
			if block.Text == "" && len(block.Citations) != 0 {
				return nil, fmt.Errorf("%w: anthropic: content[%d]: citations require text in their block", chat.ErrInvalidResponse, i)
			}
			if block.Text != "" {
				part := chat.NewTextPart(block.Text)
				for citationIndex := range block.Citations {
					citation, include, citationErr := mapProtocolTextCitation(block.Citations[citationIndex], documents)
					if citationErr != nil {
						return nil, fmt.Errorf("anthropic: content[%d].citations[%d]: %w", i, citationIndex, citationErr)
					}
					if include {
						part.Citations = append(part.Citations, citation)
					}
				}
				parts = append(parts, part)
			}
		case string(ReasoningBlockThinking):
			if block.Thinking == "" && block.Signature == "" {
				return nil, fmt.Errorf("%w: anthropic: content[%d]: empty thinking block", chat.ErrInvalidResponse, i)
			}
			part := chat.NewReasoningPart(block.Thinking, []byte(block.Signature))
			if err := setProtocolReasoningState(&part.Metadata, provider, ReasoningBlockThinking); err != nil {
				return nil, err
			}
			parts = append(parts, part)
		case string(ReasoningBlockRedacted):
			if block.Data == "" {
				return nil, fmt.Errorf("%w: anthropic: content[%d]: empty redacted thinking block", chat.ErrInvalidResponse, i)
			}
			part := chat.NewReasoningPart("", []byte(block.Data))
			if err := setProtocolReasoningState(&part.Metadata, provider, ReasoningBlockRedacted); err != nil {
				return nil, err
			}
			parts = append(parts, part)
		case protocolBlockToolUse:
			parts = append(parts, chat.NewToolCallPart(chat.ToolCall{
				ID:        block.ID,
				Name:      block.Name,
				Arguments: string(block.Input),
			}))
		default:
			return nil, fmt.Errorf("%w: anthropic: content[%d]: block %q cannot be replayed", errors.ErrUnsupported, i, block.Type)
		}
	}
	return parts, nil
}

func normalizeProtocolStopReason(reason sdkanthropic.StopReason) (chat.FinishReason, error) {
	switch reason {
	case "":
		return "", nil
	case sdkanthropic.StopReasonEndTurn, sdkanthropic.StopReasonStopSequence:
		return chat.FinishReasonStop, nil
	case sdkanthropic.StopReasonMaxTokens, sdkanthropic.StopReasonModelContextWindowExceeded:
		return chat.FinishReasonLength, nil
	case sdkanthropic.StopReasonToolUse:
		return chat.FinishReasonToolCalls, nil
	case sdkanthropic.StopReasonRefusal:
		return chat.FinishReasonRefusal, nil
	case sdkanthropic.StopReasonPauseTurn:
		return "", fmt.Errorf("%w: anthropic: stop reason %q requires native server-tool continuation", errors.ErrUnsupported, reason)
	default:
		return chat.FinishReasonOther, nil
	}
}

func mapProtocolTextCitation(citation sdkanthropic.TextCitationUnion, documents protocolDocumentSources) (content.Citation, bool, error) {
	return mapProtocolCitation(citation.AsAny(), documents)
}

func mapProtocolDeltaCitation(citation sdkanthropic.CitationsDeltaCitationUnion, documents protocolDocumentSources) (content.Citation, bool, error) {
	return mapProtocolCitation(citation.AsAny(), documents)
}

func mapProtocolCitation(value any, documents protocolDocumentSources) (content.Citation, bool, error) {
	switch citation := value.(type) {
	case sdkanthropic.CitationCharLocation:
		return documents.citation(citation.JSON.DocumentIndex.Raw(), citation.DocumentTitle, citation.CitedText)
	case sdkanthropic.CitationPageLocation:
		return documents.citation(citation.JSON.DocumentIndex.Raw(), citation.DocumentTitle, citation.CitedText)
	case sdkanthropic.CitationContentBlockLocation:
		return documents.citation(citation.JSON.DocumentIndex.Raw(), citation.DocumentTitle, citation.CitedText)
	case sdkanthropic.CitationsWebSearchResultLocation:
		return content.Citation{
			Source: content.CitationSource{Kind: content.CitationSourceURI, Value: citation.URL},
			Title:  citation.Title,
			Quote:  citation.CitedText,
		}, true, nil
	case sdkanthropic.CitationsSearchResultLocation:
		if citation.Source == "" {
			return content.Citation{}, false, fmt.Errorf("%w: search result citation lacks source", chat.ErrInvalidResponse)
		}
		return content.Citation{
			Source: content.CitationSource{Kind: content.CitationSourceReference, Value: citation.Source},
			Title:  citation.Title,
			Quote:  citation.CitedText,
		}, true, nil
	case nil:
		return content.Citation{}, false, nil
	default:
		return content.Citation{}, false, fmt.Errorf("unsupported citation %T", citation)
	}
}

type protocolDocumentSources []content.CitationSource

func (p protocolDocumentSources) citation(rawIndex, title, quote string) (content.Citation, bool, error) {
	index, err := strconv.ParseInt(rawIndex, 10, 64)
	if err != nil || index < 0 || index >= int64(len(p)) {
		return content.Citation{}, false, fmt.Errorf("%w: document_index %q does not identify a request document", chat.ErrInvalidResponse, rawIndex)
	}
	return content.Citation{
		Source: p[index],
		Title:  title,
		Quote:  quote,
	}, true, nil
}

type protocolStreamPhase uint8

const (
	protocolStreamAwaitingStart protocolStreamPhase = iota
	protocolStreamActive
	protocolStreamStopped
)

type protocolStreamBlock struct {
	kind        string
	open        bool
	toolID      string
	toolName    string
	searchWire  json.RawMessage
	searchInput []byte
}

func (p protocolStreamBlock) requireKind(kind string) error {
	if p.kind != kind {
		return fmt.Errorf("%w: delta requires %q block, got %q", chat.ErrInvalidResponse, kind, p.kind)
	}
	return nil
}

type protocolStreamState struct {
	provider       string
	streamEventKey string
	id             string
	model          string
	documents      protocolDocumentSources
	discovery      *messagesDiscovery
	blocks         map[int64]protocolStreamBlock
	usage          messagesUsage
	finish         chat.FinishReason
	phase          protocolStreamPhase
}

func newProtocolStreamState(provider string, documents protocolDocumentSources) *protocolStreamState {
	return &protocolStreamState{
		provider:       provider,
		streamEventKey: protocolStreamEventExtensionKey(provider),
		documents:      documents,
		blocks:         make(map[int64]protocolStreamBlock),
	}
}

func (p *protocolStreamState) mapEvent(event sdkanthropic.MessageStreamEventUnion) (*chat.ResponseDelta, error) {
	value := event.AsAny()
	if err := p.admit(event, value); err != nil {
		return nil, err
	}
	response := &chat.ResponseDelta{Metadata: &chat.ResponseMetadata{ID: p.id, Model: p.model}}
	if err := response.Metadata.Extra.Set(p.streamEventKey, json.RawMessage(event.RawJSON())); err != nil {
		return nil, err
	}
	switch value := value.(type) {
	case sdkanthropic.MessageStartEvent:
		if p.phase != protocolStreamAwaitingStart {
			return nil, fmt.Errorf("%w: anthropic: stream: more than one message_start", chat.ErrInvalidResponse)
		}
		parts, err := p.mapMessageStart(value, response)
		if err != nil {
			return nil, err
		}
		response.Parts = parts
		p.phase = protocolStreamActive
	case sdkanthropic.ContentBlockStartEvent:
		parts, err := p.startBlock(value)
		if err != nil {
			return nil, err
		}
		response.Parts = parts
	case sdkanthropic.ContentBlockDeltaEvent:
		parts, err := p.extendBlock(value)
		if err != nil {
			return nil, err
		}
		response.Parts = parts
	case sdkanthropic.MessageDeltaEvent:
		if err := p.requireClosedBlocks(); err != nil {
			return nil, err
		}
		if err := p.mapMessageDelta(value, response); err != nil {
			return nil, err
		}
	case sdkanthropic.ContentBlockStopEvent:
		parts, err := p.stopBlock(value)
		if err != nil {
			return nil, err
		}
		response.Parts = parts
	case sdkanthropic.MessageStopEvent:
		if p.finish == "" {
			return nil, fmt.Errorf("%w: anthropic: stream: message_stop without a finish reason", chat.ErrInvalidResponse)
		}
		p.phase = protocolStreamStopped
	}
	usage, err := p.usage.snapshot()
	if err != nil {
		return nil, err
	}
	response.Metadata.Usage = usage
	if err := response.Validate(); err != nil {
		return nil, fmt.Errorf("anthropic: mapped stream response: %w", err)
	}
	return response, nil
}

func (p *protocolStreamState) admit(event sdkanthropic.MessageStreamEventUnion, value any) error {
	var wireErr error
	if value == nil {
		wireErr = validateResponseWire[struct {
			Type responseWireString `json:"type"`
		}](event.RawJSON())
	} else {
		wireErr = validateResponseWire[responseEventWire](event.RawJSON())
	}
	if wireErr != nil {
		return fmt.Errorf("%w: anthropic: stream event: %w", chat.ErrInvalidResponse, wireErr)
	}
	if p.phase == protocolStreamStopped {
		return fmt.Errorf("%w: anthropic: stream: event after message_stop", chat.ErrInvalidResponse)
	}
	switch value.(type) {
	case sdkanthropic.ContentBlockStartEvent, sdkanthropic.ContentBlockDeltaEvent, sdkanthropic.ContentBlockStopEvent:
		// The SDK also decodes a missing, fractional, or boolean index.
		index, err := strconv.ParseInt(event.JSON.Index.Raw(), 10, 64)
		if err != nil || index < 0 {
			return fmt.Errorf("%w: anthropic: %s requires a nonnegative integer index", chat.ErrInvalidResponse, event.Type)
		}
	}
	_, startsMessage := value.(sdkanthropic.MessageStartEvent)
	if value != nil && !startsMessage && p.phase == protocolStreamAwaitingStart {
		return fmt.Errorf("%w: anthropic: stream: %s before message_start", chat.ErrInvalidResponse, event.Type)
	}
	return nil
}

func (p *protocolStreamState) startBlock(event sdkanthropic.ContentBlockStartEvent) ([]chat.PartDelta, error) {
	if p.finish != "" {
		return nil, fmt.Errorf("%w: anthropic: stream: content block %d started after the finish reason", chat.ErrInvalidResponse, event.Index)
	}
	if _, exists := p.blocks[event.Index]; exists {
		return nil, fmt.Errorf("%w: anthropic: stream: content block %d started twice", chat.ErrInvalidResponse, event.Index)
	}
	parts, err := p.mapBlockStart(event)
	if err != nil {
		return nil, err
	}
	block := protocolStreamBlock{kind: event.ContentBlock.Type, open: true}
	if block.kind == protocolServerToolUse || block.kind == protocolSearchResult {
		block.searchWire = json.RawMessage(event.ContentBlock.RawJSON())
	}
	if block.kind == protocolBlockToolUse {
		block.toolID = event.ContentBlock.ID
		block.toolName = event.ContentBlock.Name
	}
	p.blocks[event.Index] = block
	return parts, nil
}

func (p *protocolStreamState) extendBlock(event sdkanthropic.ContentBlockDeltaEvent) ([]chat.PartDelta, error) {
	if p.finish != "" {
		return nil, fmt.Errorf("%w: anthropic: stream: content block %d changed after the finish reason", chat.ErrInvalidResponse, event.Index)
	}
	block, exists := p.blocks[event.Index]
	if !exists || !block.open {
		return nil, fmt.Errorf("%w: anthropic: stream: content block %d changed without an open block", chat.ErrInvalidResponse, event.Index)
	}
	if block.kind == protocolServerToolUse {
		input, ok := event.Delta.AsAny().(sdkanthropic.InputJSONDelta)
		if !ok || len(input.PartialJSON) > 16<<10-len(block.searchInput) {
			return nil, fmt.Errorf("%w: malformed or oversized Anthropic search input", chat.ErrInvalidResponse)
		}
		block.searchInput = append(block.searchInput, input.PartialJSON...)
		p.blocks[event.Index] = block
		return nil, nil
	}
	part, include, err := p.mapBlockDelta(event, block)
	if err != nil {
		return nil, fmt.Errorf("anthropic: stream: content block %d: %w", event.Index, err)
	}
	if !include {
		return nil, nil
	}
	part.Index = int(event.Index)
	return []chat.PartDelta{part}, nil
}

func (p *protocolStreamState) stopBlock(event sdkanthropic.ContentBlockStopEvent) ([]chat.PartDelta, error) {
	block := p.blocks[event.Index]
	if !block.open {
		return nil, fmt.Errorf("%w: anthropic: stream: content block %d stopped without an open block", chat.ErrInvalidResponse, event.Index)
	}
	block.open = false
	p.blocks[event.Index] = block
	if block.searchWire == nil {
		return nil, nil
	}
	wire := block.searchWire
	if len(block.searchInput) != 0 {
		var object map[string]json.RawMessage
		if err := jsonv2.Unmarshal(wire, &object); err != nil {
			return nil, err
		}
		object["input"] = block.searchInput
		encoded, err := jsonv2.Marshal(object, jsonv2.Deterministic(true))
		if err != nil {
			return nil, err
		}
		wire = encoded
	}
	return p.searchDelta(wire, int(event.Index))
}

func (p *protocolStreamState) requireClosedBlocks() error {
	for _, index := range slices.Sorted(maps.Keys(p.blocks)) {
		if p.blocks[index].open {
			return fmt.Errorf("%w: anthropic: stream: content block %d has no content_block_stop", chat.ErrInvalidResponse, index)
		}
	}
	return nil
}

func (p *protocolStreamState) mapMessageStart(event sdkanthropic.MessageStartEvent, response *chat.ResponseDelta) ([]chat.PartDelta, error) {
	p.id = event.Message.ID
	p.model = string(event.Message.Model)
	response.Metadata.ID = p.id
	response.Metadata.Model = p.model
	if err := p.usage.observe(event.Message.JSON.Usage.Raw(), response.Metadata); err != nil {
		return nil, err
	}
	var deltas []chat.PartDelta
	for index, block := range event.Message.Content {
		blockDeltas, err := p.mapContentBlock(block, index)
		if err != nil {
			return nil, err
		}
		deltas = append(deltas, blockDeltas...)
	}
	return deltas, nil
}

func (p *protocolStreamState) mapContentBlock(block sdkanthropic.ContentBlockUnion, index int) ([]chat.PartDelta, error) {
	if block.Type == protocolServerToolUse || block.Type == protocolSearchResult {
		return p.searchDelta(json.RawMessage(block.RawJSON()), index)
	}
	if block.Type == protocolBlockToolUse {
		if err := p.discovery.admitCall(block.Name); err != nil {
			return nil, err
		}
	}
	parts, err := mapProtocolContent([]sdkanthropic.ContentBlockUnion{block}, p.provider, p.documents)
	if err != nil {
		return nil, err
	}
	deltas, err := protocolPartsAsDeltas(parts)
	if err != nil {
		return nil, err
	}
	for position := range deltas {
		deltas[position].Index = index
	}
	return deltas, nil
}

func (p *protocolStreamState) searchDelta(raw json.RawMessage, index int) ([]chat.PartDelta, error) {
	item, err := p.discovery.item(raw)
	if err != nil {
		return nil, err
	}
	delta := chat.NewToolDiscoveryDelta(item)
	delta.Index = index
	return []chat.PartDelta{delta}, nil
}

func (p *protocolStreamState) mapMessageDelta(event sdkanthropic.MessageDeltaEvent, response *chat.ResponseDelta) error {
	finish, err := normalizeProtocolStopReason(event.Delta.StopReason)
	if err != nil {
		return err
	}
	if finish != "" {
		if err := p.discovery.finishResponse(finish); err != nil {
			return err
		}
		if p.finish != "" {
			return fmt.Errorf("%w: anthropic: stream: more than one finish reason", chat.ErrInvalidResponse)
		}
		p.finish = finish
	}
	response.Metadata.NativeFinishReason = string(event.Delta.StopReason)
	if err := p.usage.observe(event.JSON.Usage.Raw(), response.Metadata); err != nil {
		return err
	}
	if event.Delta.StopSequence != "" {
		if err := response.Metadata.Extra.Set(protocolStopSequenceKey, event.Delta.StopSequence); err != nil {
			return err
		}
	}
	return nil
}

func (p *protocolStreamState) finished() bool {
	return p.phase == protocolStreamStopped
}

func (p *protocolStreamState) complete(delta *chat.ResponseDelta) (*chat.ResponseDelta, error) {
	if delta == nil || !p.finished() || p.finish == "" {
		return nil, fmt.Errorf("%w: anthropic: stream: missing terminal response", chat.ErrInvalidResponse)
	}
	delta.FinishReason = p.finish
	if err := delta.Validate(); err != nil {
		return nil, fmt.Errorf("anthropic: terminal stream response: %w", err)
	}
	return delta, nil
}

func protocolPartsAsDeltas(parts []chat.Part) ([]chat.PartDelta, error) {
	deltas := make([]chat.PartDelta, 0, len(parts))
	for index := range parts {
		part := parts[index]
		switch part.Kind {
		case chat.PartText:
			delta := chat.NewTextDelta(part.Text)
			delta.Metadata = part.Metadata.Clone()
			deltas = append(deltas, delta)
			for citationIndex := range part.Citations {
				deltas = append(deltas, chat.NewCitationDelta(part.Citations[citationIndex]))
			}
		case chat.PartReasoning:
			delta := chat.NewReasoningDelta(part.Text, part.ReasoningState)
			delta.Metadata = part.Metadata.Clone()
			deltas = append(deltas, delta)
		case chat.PartToolCall:
			delta := chat.NewToolCallDelta(chat.ToolCallDelta{
				ID: part.ToolCall.ID, Name: part.ToolCall.Name, Arguments: part.ToolCall.Arguments,
			})
			delta.Metadata = part.Metadata.Clone()
			deltas = append(deltas, delta)
		case chat.PartRefusal:
			deltas = append(deltas, chat.NewRefusalDelta(part.Text))
		default:
			return nil, fmt.Errorf("anthropic: stream content[%d]: unsupported part %q", index, part.Kind)
		}
	}
	return deltas, nil
}

func (p *protocolStreamState) mapBlockStart(event sdkanthropic.ContentBlockStartEvent) ([]chat.PartDelta, error) {
	block := event.ContentBlock
	switch block.Type {
	case protocolServerToolUse, protocolSearchResult:
		return nil, nil
	case protocolBlockText:
		return p.mapContentBlock(sdkanthropic.ContentBlockUnion{Type: block.Type, Text: block.Text, Citations: block.Citations}, int(event.Index))
	case string(ReasoningBlockThinking):
		if block.Thinking == "" && block.Signature == "" {
			return nil, nil
		}
		part := chat.NewReasoningDelta(block.Thinking, []byte(block.Signature))
		part.Index = int(event.Index)
		if err := setProtocolReasoningState(&part.Metadata, p.provider, ReasoningBlockThinking); err != nil {
			return nil, err
		}
		return []chat.PartDelta{part}, nil
	case string(ReasoningBlockRedacted):
		if block.Data == "" {
			return nil, fmt.Errorf("%w: anthropic: stream: content block %d: empty redacted thinking block", chat.ErrInvalidResponse, event.Index)
		}
		part := chat.NewReasoningDelta("", []byte(block.Data))
		part.Index = int(event.Index)
		if err := setProtocolReasoningState(&part.Metadata, p.provider, ReasoningBlockRedacted); err != nil {
			return nil, err
		}
		return []chat.PartDelta{part}, nil
	case protocolBlockToolUse:
		if err := p.discovery.admitCall(block.Name); err != nil {
			return nil, err
		}
		for _, other := range p.blocks {
			if other.toolID == block.ID && block.ID != "" {
				return nil, fmt.Errorf("%w: anthropic: stream: tool id %q reused at content block %d", chat.ErrInvalidResponse, block.ID, event.Index)
			}
		}
		if block.ID == "" || block.Name == "" {
			return nil, fmt.Errorf("%w: anthropic: stream: tool_use start requires ID and name", chat.ErrInvalidResponse)
		}
		part := chat.NewToolCallDelta(chat.ToolCallDelta{ID: block.ID, Name: block.Name})
		part.Index = int(event.Index)
		return []chat.PartDelta{part}, nil
	default:
		return nil, fmt.Errorf("%w: anthropic: stream: content block %q cannot be replayed", errors.ErrUnsupported, block.Type)
	}
}

func (p *protocolStreamState) mapBlockDelta(event sdkanthropic.ContentBlockDeltaEvent, block protocolStreamBlock) (chat.PartDelta, bool, error) {
	switch delta := event.Delta.AsAny().(type) {
	case sdkanthropic.TextDelta:
		if err := block.requireKind(protocolBlockText); err != nil {
			return chat.PartDelta{}, false, err
		}
		if delta.Text == "" {
			return chat.PartDelta{}, false, nil
		}
		return chat.NewTextDelta(delta.Text), true, nil
	case sdkanthropic.ThinkingDelta:
		if err := block.requireKind(string(ReasoningBlockThinking)); err != nil {
			return chat.PartDelta{}, false, err
		}
		if delta.Thinking == "" {
			return chat.PartDelta{}, false, nil
		}
		part := chat.NewReasoningDelta(delta.Thinking, nil)
		if err := setProtocolReasoningState(&part.Metadata, p.provider, ReasoningBlockThinking); err != nil {
			return chat.PartDelta{}, false, err
		}
		return part, true, nil
	case sdkanthropic.SignatureDelta:
		if err := block.requireKind(string(ReasoningBlockThinking)); err != nil {
			return chat.PartDelta{}, false, err
		}
		if delta.Signature == "" {
			return chat.PartDelta{}, false, nil
		}
		part := chat.NewReasoningDelta("", []byte(delta.Signature))
		if err := setProtocolReasoningState(&part.Metadata, p.provider, ReasoningBlockThinking); err != nil {
			return chat.PartDelta{}, false, err
		}
		return part, true, nil
	case sdkanthropic.InputJSONDelta:
		if err := block.requireKind(protocolBlockToolUse); err != nil {
			return chat.PartDelta{}, false, err
		}
		return chat.NewToolCallDelta(chat.ToolCallDelta{ID: block.toolID, Name: block.toolName, Arguments: delta.PartialJSON}), true, nil
	case sdkanthropic.CitationsDelta:
		if err := block.requireKind(protocolBlockText); err != nil {
			return chat.PartDelta{}, false, err
		}
		citation, include, err := mapProtocolDeltaCitation(delta.Citation, p.documents)
		if err != nil || !include {
			return chat.PartDelta{}, false, err
		}
		return chat.NewCitationDelta(citation), true, nil
	default:
		return chat.PartDelta{}, false, fmt.Errorf("%w: content delta %q cannot be represented", errors.ErrUnsupported, event.Delta.Type)
	}
}
