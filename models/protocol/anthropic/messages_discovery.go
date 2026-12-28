package anthropic

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"slices"

	sdkanthropic "github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/packages/param"

	"github.com/Tangerg/scope/core/chat"
)

const (
	protocolServerToolUse = "server_tool_use"
	protocolSearchResult  = "tool_search_tool_result"
	protocolSearchName    = "tool_search_tool_bm25"
)

type messagesDiscovery struct {
	provider string
	mode     chat.ToolDiscoveryMode
	deferred map[string]bool
	visible  map[string]bool
	pending  map[string]bool
}

func newMessagesDiscovery(request *chat.Request, dialect Dialect) (*messagesDiscovery, error) {
	if request.Discovery == nil {
		return nil, nil
	}
	if !dialect.NativeToolDiscovery || len(request.Discovery.Groups) != 0 {
		return nil, fmt.Errorf("anthropic: %w: requested tool discovery mode or namespaces", errors.ErrUnsupported)
	}
	d := &messagesDiscovery{provider: dialect.Provider, mode: request.Discovery.Mode, deferred: make(map[string]bool), visible: make(map[string]bool), pending: make(map[string]bool)}
	for _, definition := range request.Tools {
		if definition.Name == protocolSearchName {
			return nil, fmt.Errorf("%w: reserved search tool name", chat.ErrInvalidRequest)
		}
		d.visible[definition.Name] = true
	}
	for _, definition := range request.Discovery.Deferred {
		if definition.Name == protocolSearchName {
			return nil, fmt.Errorf("%w: reserved search tool name", chat.ErrInvalidRequest)
		}
		d.deferred[definition.Name] = true
	}
	return d, nil
}

func (m *messagesDiscovery) tools(request *chat.Request) ([]sdkanthropic.ToolUnionParam, error) {
	eager, err := mapProtocolTools(request.Tools)
	if err != nil || m == nil {
		return eager, err
	}
	deferred, err := mapProtocolTools(request.Discovery.Deferred)
	if err != nil {
		return nil, err
	}
	for _, definition := range deferred {
		definition.OfTool.DeferLoading = param.NewOpt(true)
	}
	if m.mode == chat.ToolDiscoveryClient {
		return append(eager, deferred...), nil
	}
	return append(append(eager, deferred...), sdkanthropic.ToolUnionParam{
		OfToolSearchToolBm25_20251119: &sdkanthropic.ToolSearchToolBm25_20251119Param{
			Type: sdkanthropic.ToolSearchToolBm25_20251119TypeToolSearchToolBm25_20251119,
		},
	}), nil
}

func (m *messagesDiscovery) admitCall(name string) error {
	if m != nil && !m.visible[name] {
		return fmt.Errorf("%w: anthropic function %q is unavailable", chat.ErrInvalidResponse, name)
	}
	return nil
}

type searchWireBlock struct {
	Type      string         `json:"type"`
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Input     jsontext.Value `json:"input"`
	ToolUseID string         `json:"tool_use_id"`
	Content   struct {
		Type       string `json:"type"`
		References []struct {
			Type string `json:"type"`
			Name string `json:"tool_name"`
		} `json:"tool_references"`
		ErrorCode string `json:"error_code"`
	} `json:"content"`
}

func (m *messagesDiscovery) item(raw json.RawMessage) (chat.ToolDiscoveryItem, error) {
	var block searchWireBlock
	if err := jsonv2.Unmarshal(raw, &block); err != nil {
		return chat.ToolDiscoveryItem{}, fmt.Errorf("%w: decode Anthropic search block: %w", chat.ErrInvalidResponse, err)
	}
	if m == nil || m.mode != chat.ToolDiscoveryHosted {
		return chat.ToolDiscoveryItem{}, fmt.Errorf("anthropic: %w: content block %q cannot be replayed", errors.ErrUnsupported, block.Type)
	}
	item := chat.ToolDiscoveryItem{Provider: m.provider, Wire: slices.Clone(raw)}
	switch block.Type {
	case protocolServerToolUse:
		item.Kind = chat.ToolDiscoveryCall
		if block.Name != protocolSearchName {
			return item, fmt.Errorf("anthropic: %w: server tool %q", errors.ErrUnsupported, block.Name)
		}
		if block.ID == "" || m.pending[block.ID] || block.Input.Kind() != jsontext.KindBeginObject {
			return item, fmt.Errorf("%w: invalid Anthropic server search call", chat.ErrInvalidResponse)
		}
	case protocolSearchResult:
		item.Kind = chat.ToolDiscoveryOutput
		if !m.pending[block.ToolUseID] {
			return item, fmt.Errorf("%w: unpaired Anthropic search result", chat.ErrInvalidResponse)
		}
		switch block.Content.Type {
		case "tool_search_tool_search_result":
			if block.Content.References == nil {
				return item, fmt.Errorf("%w: Anthropic search result requires a reference array", chat.ErrInvalidResponse)
			}
			for _, reference := range block.Content.References {
				if reference.Type != "tool_reference" || !m.deferred[reference.Name] {
					return item, fmt.Errorf("%w: Anthropic search returned an unknown deferred tool %q", chat.ErrInvalidResponse, reference.Name)
				}
				item.Loaded = append(item.Loaded, reference.Name)
			}
		case "tool_search_tool_result_error":
			item.IsError = true
			if block.Content.ErrorCode == "" || block.Content.References != nil {
				return item, fmt.Errorf("%w: invalid Anthropic search error", chat.ErrInvalidResponse)
			}
		default:
			return item, fmt.Errorf("%w: unsupported Anthropic search result %q", chat.ErrInvalidResponse, block.Content.Type)
		}
	default:
		return item, fmt.Errorf("%w: unsupported Anthropic search block %q", chat.ErrInvalidResponse, block.Type)
	}
	if err := item.Validate(); err != nil {
		return item, err
	}
	m.track(block)
	m.load(item.Loaded)
	return item, nil
}

func (m *messagesDiscovery) track(hosted searchWireBlock) {
	if hosted.Type == protocolServerToolUse {
		m.pending[hosted.ID] = true
	} else {
		delete(m.pending, hosted.ToolUseID)
	}
}

// The API rejects a reference to a tool that the request does not define.
func (m *messagesDiscovery) load(names []string) []sdkanthropic.ToolReferenceBlockParam {
	references := make([]sdkanthropic.ToolReferenceBlockParam, 0, len(names))
	for _, name := range names {
		if m != nil && m.deferred[name] {
			references = append(references, sdkanthropic.ToolReferenceBlockParam{ToolName: name})
			m.visible[name] = true
		}
	}
	return references
}

func (m *messagesDiscovery) replay(item *chat.ToolDiscoveryItem) (sdkanthropic.ContentBlockParamUnion, error) {
	var recorded searchWireBlock
	if err := jsonv2.Unmarshal(item.Wire, &recorded); err != nil {
		return sdkanthropic.ContentBlockParamUnion{}, fmt.Errorf("decode recorded tool search: %w", err)
	}
	if m != nil && m.mode == chat.ToolDiscoveryHosted {
		m.track(recorded)
	}
	references := m.load(item.Loaded)
	if len(references) == len(item.Loaded) {
		return param.Override[sdkanthropic.ContentBlockParamUnion](item.Wire), nil
	}
	return sdkanthropic.ContentBlockParamUnion{OfToolSearchToolResult: &sdkanthropic.ToolSearchToolResultBlockParam{
		ToolUseID: recorded.ToolUseID,
		Content: sdkanthropic.ToolSearchToolResultBlockParamContentUnion{
			OfRequestToolSearchToolSearchResultBlock: &sdkanthropic.ToolSearchToolSearchResultBlockParam{ToolReferences: references},
		},
	}}, nil
}

func (m *messagesDiscovery) finishRequest() error {
	if m != nil && m.mode == chat.ToolDiscoveryClient && len(m.pending) != 0 {
		return fmt.Errorf("%w: Anthropic client search has no result", chat.ErrInvalidRequest)
	}
	return nil
}

// The API answers a hosted search at the start of the next response if the same
// turn calls a client tool.
func (m *messagesDiscovery) finishResponse(reason chat.FinishReason) error {
	if m != nil && len(m.pending) != 0 && reason != chat.FinishReasonToolCalls {
		return fmt.Errorf("%w: Anthropic hosted search has an unmatched call", chat.ErrInvalidResponse)
	}
	return nil
}

func (m *messagesDiscovery) bindClientCall(call chat.ToolCall) error {
	if m == nil || m.mode != chat.ToolDiscoveryClient || call.Name != chat.ToolSearchName {
		return nil
	}
	if m.pending[call.ID] {
		return fmt.Errorf("%w: duplicate Anthropic client search identity", chat.ErrInvalidRequest)
	}
	m.pending[call.ID] = true
	return nil
}

func (m *messagesDiscovery) clientResult(result chat.ToolResult) (sdkanthropic.ContentBlockParamUnion, error) {
	if !m.pending[result.ID] {
		return sdkanthropic.ContentBlockParamUnion{}, fmt.Errorf("%w: unpaired Anthropic client search result", chat.ErrInvalidRequest)
	}
	delete(m.pending, result.ID)
	if result.Discovery == nil && !result.IsError {
		return sdkanthropic.ContentBlockParamUnion{}, fmt.Errorf("%w: Anthropic client search lacks its disclosure", chat.ErrInvalidRequest)
	}
	var content []sdkanthropic.ToolResultBlockParamContentUnion
	if result.Discovery != nil {
		for _, reference := range m.load(result.Discovery.Loaded) {
			content = append(content, sdkanthropic.ToolResultBlockParamContentUnion{OfToolReference: &reference})
		}
	}
	if len(content) == 0 {
		text := "No matching tools."
		if result.IsError {
			text = "Tool search failed."
		}
		content = append(content, sdkanthropic.ToolResultBlockParamContentUnion{OfText: &sdkanthropic.TextBlockParam{Text: text}})
	}
	return sdkanthropic.ContentBlockParamUnion{OfToolResult: &sdkanthropic.ToolResultBlockParam{
		ToolUseID: result.ID, IsError: param.NewOpt(result.IsError), Content: content,
	}}, nil
}
