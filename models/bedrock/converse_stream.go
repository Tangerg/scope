package bedrock

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/chat"
)

type protocolBlockKind uint8

const (
	protocolTextBlock protocolBlockKind = iota + 1
	protocolReasoningTextBlock
	protocolReasoningRedactedBlock
	protocolToolBlock
)

type protocolStreamBlock struct {
	kind     protocolBlockKind
	open     bool
	toolID   string
	toolName string
}

type conversePhase uint8

const (
	converseAwaitingStart conversePhase = iota
	converseStreaming
	converseStopped
	converseMetadataReceived
)

type converseStream struct {
	model      string
	blocks     map[int32]protocolStreamBlock
	phase      conversePhase
	stopReason types.StopReason
}

func newConverseStream(model string) *converseStream {
	return &converseStream{model: model, blocks: make(map[int32]protocolStreamBlock)}
}

func (c *converseStream) terminated() bool {
	return c.phase == converseStopped || c.phase == converseMetadataReceived
}

func (c *converseStream) add(event types.ConverseStreamOutput) (*chat.ResponseDelta, bool, error) {
	if started, err := c.admit(event); started || err != nil {
		return nil, false, err
	}
	response := &chat.ResponseDelta{Metadata: &chat.ResponseMetadata{Model: c.model}}
	var nativeValue any
	var nativeKey string
	switch typed := event.(type) {
	case *types.ConverseStreamOutputMemberContentBlockStart:
		part, err := c.startBlock(typed.Value)
		if err != nil {
			return nil, false, err
		}
		response.Parts = []chat.PartDelta{part}
	case *types.ConverseStreamOutputMemberContentBlockDelta:
		part, include, err := c.mapDelta(typed.Value)
		if err != nil || !include {
			return nil, false, err
		}
		response.Parts = []chat.PartDelta{part}
	case *types.ConverseStreamOutputMemberContentBlockStop:
		return nil, false, c.stopBlock(typed.Value)
	case *types.ConverseStreamOutputMemberMessageStop:
		if err := c.checkMessageStop(typed.Value); err != nil {
			return nil, false, err
		}
		nativeKey, nativeValue = ChatMessageStopExtensionKey, typed.Value
	case *types.ConverseStreamOutputMemberMetadata:
		response.Metadata.Usage = mapProtocolUsage(typed.Value.Usage)
		nativeKey, nativeValue = ChatMetadataExtensionKey, typed.Value
	default:
		return nil, false, fmt.Errorf("bedrock: stream: %w: event %T", errors.ErrUnsupported, event)
	}
	if nativeValue != nil {
		native, err := marshalProtocolJSON(nativeValue)
		if err != nil {
			return nil, false, fmt.Errorf("bedrock: encode stream metadata: %w", err)
		}
		if err := response.Metadata.Extra.Set(nativeKey, json.RawMessage(native)); err != nil {
			return nil, false, err
		}
	}
	if err := response.Validate(); err != nil {
		return nil, false, fmt.Errorf("bedrock: stream response: %w", err)
	}
	switch typed := event.(type) {
	case *types.ConverseStreamOutputMemberMessageStop:
		c.stopReason = typed.Value.StopReason
		c.phase = converseStopped
	case *types.ConverseStreamOutputMemberMetadata:
		c.phase = converseMetadataReceived
	}
	return response, true, nil
}

func (c *converseStream) admit(event types.ConverseStreamOutput) (bool, error) {
	if lo.IsNil(event) {
		return false, fmt.Errorf("bedrock: stream: %w: missing event", chat.ErrInvalidResponse)
	}
	if c.phase == converseMetadataReceived {
		return false, fmt.Errorf("bedrock: stream: %w: event after metadata", chat.ErrInvalidResponse)
	}
	if start, ok := event.(*types.ConverseStreamOutputMemberMessageStart); ok {
		if c.phase != converseAwaitingStart || start.Value.Role != types.ConversationRoleAssistant {
			return false, fmt.Errorf("bedrock: stream: %w: duplicate messageStart or non-assistant role", chat.ErrInvalidResponse)
		}
		c.phase = converseStreaming
		return true, nil
	}
	_, metadata := event.(*types.ConverseStreamOutputMemberMetadata)
	switch {
	case c.phase == converseAwaitingStart:
		return false, fmt.Errorf("bedrock: stream: %w: event before messageStart", chat.ErrInvalidResponse)
	case c.terminated() && !metadata:
		return false, fmt.Errorf("bedrock: stream: %w: event after messageStop", chat.ErrInvalidResponse)
	case !c.terminated() && metadata:
		return false, fmt.Errorf("bedrock: stream: %w: metadata before messageStop", chat.ErrInvalidResponse)
	default:
		return false, nil
	}
}

// Converse announces only a tool block before its first delta.
func (c *converseStream) startBlock(start types.ContentBlockStartEvent) (chat.PartDelta, error) {
	index, err := protocolBlockIndex(start.ContentBlockIndex)
	if err != nil {
		return chat.PartDelta{}, err
	}
	if lo.IsNil(start.Start) {
		return chat.PartDelta{}, fmt.Errorf("bedrock: stream: %w: missing content block start payload", chat.ErrInvalidResponse)
	}
	tool, ok := start.Start.(*types.ContentBlockStartMemberToolUse)
	if !ok {
		return chat.PartDelta{}, fmt.Errorf("bedrock: stream: %w: content block start %T", errors.ErrUnsupported, start.Start)
	}
	if tool.Value.Type != "" {
		return chat.PartDelta{}, fmt.Errorf("bedrock: stream: %w: tool use type %q", errors.ErrUnsupported, tool.Value.Type)
	}
	if tool.Value.ToolUseId == nil || *tool.Value.ToolUseId == "" || tool.Value.Name == nil || *tool.Value.Name == "" {
		return chat.PartDelta{}, fmt.Errorf("bedrock: stream: %w: toolUse content block opened without an id or name", chat.ErrInvalidResponse)
	}
	if _, exists := c.blocks[index]; exists {
		return chat.PartDelta{}, fmt.Errorf("bedrock: stream: %w: content block %d started twice", chat.ErrInvalidResponse, index)
	}
	for _, other := range c.blocks {
		if other.kind == protocolToolBlock && other.toolID == *tool.Value.ToolUseId {
			return chat.PartDelta{}, fmt.Errorf("bedrock: stream: %w: tool id %q reused at content block %d", chat.ErrInvalidResponse, other.toolID, index)
		}
	}
	part := chat.NewToolCallDelta(chat.ToolCallDelta{ID: *tool.Value.ToolUseId, Name: *tool.Value.Name})
	part.Index = int(index)
	if err := part.Validate(); err != nil {
		return chat.PartDelta{}, err
	}
	c.blocks[index] = protocolStreamBlock{kind: protocolToolBlock, open: true, toolID: *tool.Value.ToolUseId, toolName: *tool.Value.Name}
	return part, nil
}

func (c *converseStream) stopBlock(stop types.ContentBlockStopEvent) error {
	index, err := protocolBlockIndex(stop.ContentBlockIndex)
	if err != nil {
		return err
	}
	block, exists := c.blocks[index]
	if !exists || !block.open {
		return fmt.Errorf("bedrock: stream: %w: content block %d is not open", chat.ErrInvalidResponse, index)
	}
	block.open = false
	c.blocks[index] = block
	return nil
}

func (c *converseStream) checkMessageStop(stop types.MessageStopEvent) error {
	if stop.StopReason == "" {
		return fmt.Errorf("bedrock: stream: %w: missing stop reason", chat.ErrInvalidResponse)
	}
	for index, block := range c.blocks {
		if block.open {
			return fmt.Errorf("bedrock: stream: %w: content block %d is still open at messageStop", chat.ErrInvalidResponse, index)
		}
	}
	return nil
}

func (c *converseStream) complete(delta *chat.ResponseDelta) (*chat.ResponseDelta, error) {
	if delta == nil || !c.terminated() {
		return nil, fmt.Errorf("bedrock: stream: %w: missing terminal response", chat.ErrInvalidResponse)
	}
	delta.FinishReason = mapProtocolStopReason(c.stopReason)
	delta.Metadata.NativeFinishReason = string(c.stopReason)
	if err := delta.Validate(); err != nil {
		return nil, fmt.Errorf("bedrock: terminal stream response: %w", err)
	}
	return delta, nil
}

func protocolBlockIndex(index *int32) (int32, error) {
	if index == nil || *index < 0 {
		return 0, fmt.Errorf("bedrock: stream: %w: missing or negative content block index", chat.ErrInvalidResponse)
	}
	return *index, nil
}

func (c *converseStream) mapDelta(delta types.ContentBlockDeltaEvent) (chat.PartDelta, bool, error) {
	index, err := protocolBlockIndex(delta.ContentBlockIndex)
	if err != nil {
		return chat.PartDelta{}, false, err
	}
	if lo.IsNil(delta.Delta) {
		return chat.PartDelta{}, false, fmt.Errorf("bedrock: stream: %w: missing content block delta payload", chat.ErrInvalidResponse)
	}
	var kind protocolBlockKind
	var part chat.PartDelta
	switch value := delta.Delta.(type) {
	case *types.ContentBlockDeltaMemberText:
		kind = protocolTextBlock
		part = chat.NewTextDelta(value.Value)
	case *types.ContentBlockDeltaMemberReasoningContent:
		kind, part, err = mapReasoningDelta(value.Value)
		if err != nil {
			return chat.PartDelta{}, false, err
		}
	case *types.ContentBlockDeltaMemberToolUse:
		kind = protocolToolBlock
		if value.Value.Input == nil {
			return chat.PartDelta{}, false, fmt.Errorf("bedrock: stream: %w: missing tool input", chat.ErrInvalidResponse)
		}
		block := c.blocks[index]
		part = chat.NewToolCallDelta(chat.ToolCallDelta{ID: block.toolID, Name: block.toolName, Arguments: *value.Value.Input})
	default:
		return chat.PartDelta{}, false, fmt.Errorf("bedrock: stream: %w: content block delta %T", errors.ErrUnsupported, delta.Delta)
	}
	if err := c.admitDelta(index, kind); err != nil {
		return chat.PartDelta{}, false, err
	}
	part.Index = int(index)
	include := part.Text != "" || len(part.ReasoningState) != 0 || part.ToolCall != nil && part.ToolCall.Arguments != ""
	if include {
		if err := part.Validate(); err != nil {
			return chat.PartDelta{}, false, err
		}
	}
	return part, include, nil
}

func (c *converseStream) admitDelta(index int32, kind protocolBlockKind) error {
	block, exists := c.blocks[index]
	if exists && (!block.open || block.kind != kind) || !exists && kind == protocolToolBlock {
		return fmt.Errorf("bedrock: stream: %w: delta for closed, mismatched, or unopened tool content block %d", chat.ErrInvalidResponse, index)
	}
	if !exists {
		c.blocks[index] = protocolStreamBlock{kind: kind, open: true}
	}
	return nil
}

func mapReasoningDelta(delta types.ReasoningContentBlockDelta) (protocolBlockKind, chat.PartDelta, error) {
	if lo.IsNil(delta) {
		return 0, chat.PartDelta{}, fmt.Errorf("bedrock: stream: %w: missing reasoning delta payload", chat.ErrInvalidResponse)
	}
	kind, reasoningKind := protocolReasoningTextBlock, ReasoningBlockText
	var part chat.PartDelta
	switch reasoning := delta.(type) {
	case *types.ReasoningContentBlockDeltaMemberText:
		part = chat.NewReasoningDelta(reasoning.Value, nil)
	case *types.ReasoningContentBlockDeltaMemberSignature:
		part = chat.NewReasoningDelta("", []byte(reasoning.Value))
	case *types.ReasoningContentBlockDeltaMemberRedactedContent:
		kind, reasoningKind = protocolReasoningRedactedBlock, ReasoningBlockRedacted
		part = chat.NewReasoningDelta("", reasoning.Value)
	default:
		return 0, chat.PartDelta{}, fmt.Errorf("bedrock: stream: %w: reasoning delta %T", errors.ErrUnsupported, delta)
	}
	if err := setReasoningKind(&part.Metadata, reasoningKind); err != nil {
		return 0, chat.PartDelta{}, err
	}
	return kind, part, nil
}
