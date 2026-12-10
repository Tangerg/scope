package openai

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"slices"

	openaisdk "github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/packages/param"
	"github.com/openai/openai-go/v4/responses"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

const (
	responsesSearchCall      = "tool_search_call"
	responsesSearchOutput    = "tool_search_output"
	responsesSearchServer    = "server"
	responsesSearchClient    = "client"
	responsesSearchItemIDKey = "openai/tool_search_item_id"
)

type discoveryOffer struct {
	definition tool.Definition
	namespace  string
	wireName   string
	deferred   bool
}

type discoveryWireName struct{ namespace, name string }

// responsesDiscovery binds both directions of the hosted wire projection to
// the same catalog. Visibility here is scoped to one invocation's replay and
// completed stream items.
type responsesDiscovery struct {
	mode    corechat.ToolDiscoveryMode
	offers  map[string]discoveryOffer
	active  map[string]bool
	groups  []corechat.ToolGroup
	pending map[string]bool
	names   map[discoveryWireName]string
}

func newResponsesDiscovery(request *corechat.Request, provider string) (*responsesDiscovery, error) {
	if request.Discovery == nil {
		return nil, nil
	}
	if provider != Provider {
		return nil, fmt.Errorf("openai responses: %w: native tool discovery", errors.ErrUnsupported)
	}
	catalog := &responsesDiscovery{mode: request.Discovery.Mode, offers: make(map[string]discoveryOffer), active: make(map[string]bool), groups: request.Discovery.Groups, pending: make(map[string]bool), names: make(map[discoveryWireName]string)}
	for _, definition := range request.Tools {
		catalog.offers[definition.Name] = discoveryOffer{definition: definition, wireName: definition.Name}
		catalog.active[definition.Name] = true
	}
	for _, definition := range request.Discovery.Deferred {
		catalog.offers[definition.Name] = discoveryOffer{definition: definition, deferred: true, wireName: definition.Name}
	}
	for _, group := range catalog.groups {
		for _, name := range group.Tools {
			offer := catalog.offers[name]
			offer.namespace = group.Name
			if alias, configured := group.Aliases[name]; configured {
				offer.wireName = alias
			}
			catalog.offers[name] = offer
		}
	}
	for name, offer := range catalog.offers {
		catalog.names[discoveryWireName{offer.namespace, offer.wireName}] = name
	}
	return catalog, nil
}

func (r *responsesDiscovery) tools(request *corechat.Request) ([]responses.ToolUnionParam, error) {
	if r == nil {
		return mapResponsesTools(request.Tools)
	}
	if r.mode == corechat.ToolDiscoveryClient {
		eager := slices.DeleteFunc(slices.Clone(request.Tools), func(definition tool.Definition) bool { return definition.Name == corechat.ToolSearchName })
		search := r.offers[corechat.ToolSearchName].definition
		tools, err := r.projectTools(eager)
		if err != nil {
			return nil, err
		}
		return append(tools, responses.ToolUnionParam{OfToolSearch: &responses.ToolSearchToolParam{
			Execution: responsesSearchClient, Description: openaisdk.String(search.Description), Parameters: search.InputSchema,
		}}), nil
	}
	tools, err := r.projectTools(slices.Concat(request.Tools, request.Discovery.Deferred))
	if err != nil {
		return nil, err
	}
	return append(tools, responses.ToolUnionParam{OfToolSearch: &responses.ToolSearchToolParam{}}), nil
}

func (r *responsesDiscovery) projectTools(definitions []tool.Definition) ([]responses.ToolUnionParam, error) {
	encoded, err := mapResponsesTools(definitions)
	if err != nil {
		return nil, err
	}
	functions := make(map[string]*responses.FunctionToolParam, len(encoded))
	var tools []responses.ToolUnionParam
	for _, value := range encoded {
		function := value.OfFunction
		offer := r.offers[function.Name]
		if offer.deferred {
			function.DeferLoading = openaisdk.Bool(true)
		}
		if offer.namespace == "" {
			tools = append(tools, value)
		}
		functions[function.Name] = function
	}
	for _, group := range r.groups {
		var members []responses.NamespaceToolToolUnionParam
		for _, name := range group.Tools {
			function := functions[name]
			if function == nil {
				continue
			}
			members = append(members, responses.NamespaceToolToolUnionParam{OfFunction: &responses.NamespaceToolToolFunctionParam{
				Name: r.offers[name].wireName, Parameters: function.Parameters, Description: function.Description,
				Strict: function.Strict, DeferLoading: function.DeferLoading,
			}})
		}
		if len(members) != 0 {
			tools = append(tools, responses.ToolUnionParam{OfNamespace: &responses.NamespaceToolParam{Name: group.Name, Description: group.Description, Tools: members}})
		}
	}
	return tools, nil
}

func (r *responsesDiscovery) callName(wireName, namespace string) (string, error) {
	if r == nil {
		if namespace != "" {
			return "", fmt.Errorf("%w: namespaced function call requires tool discovery", corechat.ErrInvalidResponse)
		}
		return wireName, nil
	}
	name, found := r.names[discoveryWireName{namespace, wireName}]
	if !found || !r.active[name] || name == corechat.ToolSearchName && r.mode == corechat.ToolDiscoveryClient {
		return "", fmt.Errorf("%w: function %q is unavailable in namespace %q", corechat.ErrInvalidResponse, wireName, namespace)
	}
	return name, nil
}

func (r *responsesDiscovery) replay(item *corechat.ToolDiscoveryItem) (responses.ResponseInputItemUnionParam, error) {
	if r == nil || item.Provider != Provider {
		return responses.ResponseInputItemUnionParam{}, fmt.Errorf("%w: discovery item requires its original Responses protocol", errors.ErrUnsupported)
	}
	projected, err := r.item(jsontext.Value(item.Wire))
	if err != nil {
		return responses.ResponseInputItemUnionParam{}, err
	}
	if projected.Kind != item.Kind || projected.IsError != item.IsError || !slices.Equal(projected.Loaded, item.Loaded) {
		return responses.ResponseInputItemUnionParam{}, fmt.Errorf("%w: discovery replay changes the loaded tools", corechat.ErrInvalidRequest)
	}
	return param.Override[responses.ResponseInputItemUnionParam](json.RawMessage(projected.Wire)), nil
}

type discoveryWireItem struct {
	ID        string              `json:"id"`
	CallID    string              `json:"call_id"`
	Type      string              `json:"type"`
	Execution string              `json:"execution"`
	Status    string              `json:"status"`
	Arguments jsontext.Value      `json:"arguments"`
	Tools     []discoveryWireTool `json:"tools"`
}

type discoveryWireTool struct {
	Type       string              `json:"type"`
	Name       string              `json:"name"`
	Parameters jsontext.Value      `json:"parameters"`
	Tools      []discoveryWireTool `json:"tools"`
}

func (r *responsesDiscovery) item(raw jsontext.Value) (*corechat.ToolDiscoveryItem, error) {
	var wire discoveryWireItem
	if err := jsonv2.Unmarshal(raw, &wire); err != nil {
		return nil, fmt.Errorf("%w: decode tool search item: %w", corechat.ErrInvalidResponse, err)
	}
	if r == nil || r.mode != corechat.ToolDiscoveryHosted || wire.Execution != responsesSearchServer {
		return nil, fmt.Errorf("%w: Responses tool search execution %q", errors.ErrUnsupported, wire.Execution)
	}
	if wire.Status != "completed" {
		return nil, fmt.Errorf("%w: tool search item must be complete", corechat.ErrInvalidResponse)
	}
	item := &corechat.ToolDiscoveryItem{Provider: Provider, Wire: json.RawMessage(raw.Clone())}
	switch wire.Type {
	case responsesSearchCall:
		item.Kind = corechat.ToolDiscoveryCall
		if wire.Arguments.Kind() != jsontext.KindBeginObject || wire.Tools != nil {
			return nil, fmt.Errorf("%w: hosted tool search call requires object arguments", corechat.ErrInvalidResponse)
		}
	case responsesSearchOutput:
		item.Kind = corechat.ToolDiscoveryOutput
		if wire.Tools == nil {
			return nil, fmt.Errorf("%w: hosted tool search output requires a tool array", corechat.ErrInvalidResponse)
		}
		for _, candidate := range wire.Tools {
			switch candidate.Type {
			case "function":
				name, err := r.admitDefinition(candidate, "")
				if err != nil {
					return nil, err
				}
				item.Loaded = append(item.Loaded, name)
			case "namespace":
				if candidate.Name == "" || len(candidate.Tools) == 0 {
					return nil, fmt.Errorf("%w: tool search output contains an empty namespace", corechat.ErrInvalidResponse)
				}
				for _, member := range candidate.Tools {
					name, err := r.admitDefinition(member, candidate.Name)
					if err != nil {
						return nil, err
					}
					item.Loaded = append(item.Loaded, name)
				}
			default:
				return nil, fmt.Errorf("%w: hosted tool search returned %q", errors.ErrUnsupported, candidate.Type)
			}
		}
	default:
		return nil, fmt.Errorf("%w: unknown discovery item %q", errors.ErrUnsupported, wire.Type)
	}
	if err := item.Validate(); err != nil {
		return nil, err
	}
	for _, name := range item.Loaded {
		r.active[name] = true
	}
	return item, nil
}

func (r *responsesDiscovery) clientSearchDelta(raw jsontext.Value) (corechat.PartDelta, error) {
	var wire discoveryWireItem
	if err := jsonv2.Unmarshal(raw, &wire); err != nil {
		return corechat.PartDelta{}, fmt.Errorf("%w: decode client search call: %w", corechat.ErrInvalidResponse, err)
	}
	if wire.Type != responsesSearchCall || wire.Execution != responsesSearchClient || wire.Status != "completed" || wire.CallID == "" || wire.Arguments.Kind() != jsontext.KindBeginObject || wire.Tools != nil {
		return corechat.PartDelta{}, fmt.Errorf("%w: invalid client search call", corechat.ErrInvalidResponse)
	}
	delta := corechat.NewToolCallDelta(corechat.ToolCallDelta{ID: wire.CallID, Name: corechat.ToolSearchName, Arguments: string(wire.Arguments)})
	if wire.ID != "" {
		if err := delta.Metadata.Set(responsesSearchItemIDKey, wire.ID); err != nil {
			return corechat.PartDelta{}, err
		}
	}
	return delta, nil
}

func (r *responsesDiscovery) clientCall(part corechat.Part) (responses.ResponseInputItemUnionParam, error) {
	call := part.ToolCall
	if r.pending[call.ID] || jsontext.Value(call.Arguments).Kind() != jsontext.KindBeginObject || !jsontext.Value(call.Arguments).IsValid() {
		return responses.ResponseInputItemUnionParam{}, fmt.Errorf("%w: invalid client search replay", corechat.ErrInvalidRequest)
	}
	item := responses.ResponseInputItemToolSearchCallParam{
		CallID: openaisdk.String(call.ID), Arguments: json.RawMessage(call.Arguments), Status: "completed", Execution: responsesSearchClient,
	}
	if id, found, err := part.Metadata.Decode[string](responsesSearchItemIDKey); err != nil {
		return responses.ResponseInputItemUnionParam{}, err
	} else if found {
		item.ID = openaisdk.String(id)
	}
	r.pending[call.ID] = true
	return responses.ResponseInputItemUnionParam{OfToolSearchCall: &item}, nil
}

type clientSearchOutput struct {
	Type      string                     `json:"type"`
	Execution string                     `json:"execution"`
	CallID    string                     `json:"call_id"`
	Status    string                     `json:"status"`
	Tools     []responses.ToolUnionParam `json:"tools"`
}

func (r *responsesDiscovery) clientResult(result corechat.ToolResult) (responses.ResponseInputItemUnionParam, error) {
	if !r.pending[result.ID] || result.Discovery == nil && !result.IsError {
		return responses.ResponseInputItemUnionParam{}, fmt.Errorf("%w: unpaired or incomplete client search result", corechat.ErrInvalidRequest)
	}
	item := clientSearchOutput{Type: responsesSearchOutput, Execution: responsesSearchClient, CallID: result.ID, Status: "completed"}
	if result.IsError {
		item.Status = "incomplete"
	}
	var definitions []tool.Definition
	if result.Discovery != nil {
		for _, name := range result.Discovery.Loaded {
			offer, found := r.offers[name]
			if !found || !offer.deferred {
				return responses.ResponseInputItemUnionParam{}, fmt.Errorf("%w: client search selected unknown deferred tool %q", corechat.ErrInvalidRequest, name)
			}
			definitions = append(definitions, offer.definition)
			r.active[name] = true
		}
	}
	var err error
	item.Tools, err = r.projectTools(definitions)
	if err != nil {
		return responses.ResponseInputItemUnionParam{}, err
	}
	if item.Tools == nil {
		item.Tools = []responses.ToolUnionParam{}
	}
	raw, err := jsonv2.Marshal(item)
	if err != nil {
		return responses.ResponseInputItemUnionParam{}, err
	}
	delete(r.pending, result.ID)
	return param.Override[responses.ResponseInputItemUnionParam](json.RawMessage(raw)), nil
}

func (r *responsesDiscovery) admitDefinition(candidate discoveryWireTool, namespace string) (string, error) {
	name, found := r.names[discoveryWireName{namespace, candidate.Name}]
	offer := r.offers[name]
	if candidate.Type != "function" || !found || !offer.deferred || !equalDiscoveryJSON(candidate.Parameters, offer.definition.InputSchema.JSON()) {
		return "", fmt.Errorf("%w: discovered function %q does not match the bound catalog", corechat.ErrInvalidResponse, candidate.Name)
	}
	return name, nil
}

func equalDiscoveryJSON(left, right []byte) bool {
	a, aerr := jsontext.AppendFormat(nil, left, jsontext.ReorderRawObjects(true))
	b, berr := jsontext.AppendFormat(nil, right, jsontext.ReorderRawObjects(true))
	return aerr == nil && berr == nil && bytes.Equal(a, b)
}
