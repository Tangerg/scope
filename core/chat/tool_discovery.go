package chat

import (
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/tool"
)

type ToolDiscoveryMode string

const (
	ToolDiscoveryHosted ToolDiscoveryMode = "hosted"
	ToolDiscoveryClient ToolDiscoveryMode = "client"
	// ToolSearchName names the client search Effect in normalized messages.
	// Native discovery reserves it for the eager client search tool.
	ToolSearchName = "tool_search"
)

func (ToolDiscoveryMode) JSONSchemaEnum() []string {
	return []string{string(ToolDiscoveryHosted), string(ToolDiscoveryClient)}
}

// ToolDiscoverySupport is an optional declaration of a binding's native tool
// discovery protocol. Each binding still validates an individual request.
type ToolDiscoverySupport interface {
	SupportsToolDiscovery(mode ToolDiscoveryMode) bool
}

// ToolDiscovery contributes deferred definitions to the model request. Eager
// definitions remain in Request.Tools. Groups refer to either loading policy.
type ToolDiscovery struct {
	Mode     ToolDiscoveryMode `json:"mode"`
	Deferred []tool.Definition `json:"deferred" jsonschema:"minItems=1"`
	Groups   []ToolGroup       `json:"groups,omitzero"`
}

type ToolGroup struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Tools       []string `json:"tools" jsonschema:"minItems=1"`
	// Aliases maps bound names to names within this provider namespace.
	Aliases map[string]string `json:"aliases,omitzero"`
}

func (t *ToolDiscovery) Clone() *ToolDiscovery {
	if t == nil {
		return nil
	}
	clone := &ToolDiscovery{Mode: t.Mode, Deferred: slices.Clone(t.Deferred), Groups: slices.Clone(t.Groups)}
	for index := range clone.Groups {
		clone.Groups[index].Tools = slices.Clone(clone.Groups[index].Tools)
		clone.Groups[index].Aliases = maps.Clone(clone.Groups[index].Aliases)
	}
	return clone
}

// ValidateFor checks both the eager and deferred definitions and their shared
// namespace. A nil discovery still requires a valid, unambiguous eager catalog.
func (t *ToolDiscovery) ValidateFor(eager []tool.Definition) error {
	if err := t.validateDefinitions(eager); err != nil {
		return err
	}
	return validateToolCatalog(eager, t, nil)
}

func (t *ToolDiscovery) validateDefinitions(eager []tool.Definition) error {
	for i := range eager {
		if err := eager[i].Validate(); err != nil {
			return fmt.Errorf("%w: tools[%d]: %w", ErrInvalidRequest, i, err)
		}
	}
	if t != nil {
		for i := range t.Deferred {
			if err := t.Deferred[i].Validate(); err != nil {
				return fmt.Errorf("%w: deferred[%d]: %w", ErrInvalidRequest, i, err)
			}
		}
	}
	return nil
}

type toolNames map[string]struct{}

func (t toolNames) add(definitions []tool.Definition, reserved toolNames) error {
	for i := range definitions {
		name := definitions[i].Name
		if err := ValidateToolName(name); err != nil {
			return err
		}
		_, taken := reserved[name]
		if _, exists := t[name]; exists || taken {
			return fmt.Errorf("%w: duplicate tool definition %q", ErrInvalidRequest, name)
		}
		t[name] = struct{}{}
	}
	return nil
}

func validateToolCatalog(tools []tool.Definition, discovery *ToolDiscovery, choice *ToolChoice) error {
	eager := make(toolNames, len(tools))
	if err := eager.add(tools, nil); err != nil {
		return err
	}
	if err := choice.validateFor(eager); err != nil {
		return err
	}
	if discovery == nil {
		return nil
	}
	if (discovery.Mode != ToolDiscoveryHosted && discovery.Mode != ToolDiscoveryClient) || len(discovery.Deferred) == 0 {
		return fmt.Errorf("%w: native discovery requires a supported mode and deferred definitions", ErrInvalidRequest)
	}
	if _, found := eager[ToolSearchName]; (discovery.Mode == ToolDiscoveryClient) != found {
		return fmt.Errorf("%w: native discovery requires exactly the search authority of its mode", ErrInvalidRequest)
	}
	deferred := make(toolNames, len(discovery.Deferred))
	if err := deferred.add(discovery.Deferred, eager); err != nil {
		return err
	}
	if _, reserved := deferred[ToolSearchName]; reserved {
		return fmt.Errorf("%w: client tool search cannot be deferred", ErrInvalidRequest)
	}
	return discovery.validateGroups(eager, deferred)
}

func (t *ToolDiscovery) validateGroups(eager, deferred toolNames) error {
	groups, grouped := make(map[string]struct{}), make(map[string]struct{})
	for _, group := range t.Groups {
		if err := ValidateToolName(group.Name); err != nil {
			return fmt.Errorf("tool group: %w", err)
		}
		if !utf8.ValidString(group.Description) || strings.TrimSpace(group.Description) == "" || len(group.Tools) == 0 {
			return fmt.Errorf("%w: tool group requires a description and members", ErrInvalidRequest)
		}
		if _, duplicate := groups[group.Name]; duplicate {
			return fmt.Errorf("%w: duplicate tool group %q", ErrInvalidRequest, group.Name)
		}
		groups[group.Name] = struct{}{}
		wireNames := make(map[string]bool, len(group.Tools))
		matchedAliases := 0
		for _, name := range group.Tools {
			if name == ToolSearchName {
				return fmt.Errorf("%w: client tool search cannot belong to a namespace", ErrInvalidRequest)
			}
			_, active := eager[name]
			_, available := deferred[name]
			_, duplicate := grouped[name]
			if (!active && !available) || duplicate {
				return fmt.Errorf("%w: group member %q is undefined or already grouped", ErrInvalidRequest, name)
			}
			grouped[name] = struct{}{}
			wireName := name
			if alias, configured := group.Aliases[name]; configured {
				if err := ValidateToolName(alias); err != nil {
					return err
				}
				matchedAliases++
				wireName = alias
			}
			if wireNames[wireName] {
				return fmt.Errorf("%w: duplicate function %q in tool group", ErrInvalidRequest, wireName)
			}
			wireNames[wireName] = true
		}
		if matchedAliases != len(group.Aliases) {
			return fmt.Errorf("%w: alias targets a tool outside its group", ErrInvalidRequest)
		}
	}
	return nil
}

// ToolDiscoveryItem preserves one native discovery item at its original
// position. A binding admitting the item supplies exact model tool names and
// the native JSON needed to replay it through the same protocol.
type ToolDiscoveryItem struct {
	Provider string                `json:"provider"`
	Kind     ToolDiscoveryItemKind `json:"kind"`
	IsError  bool                  `json:"is_error,omitzero"`
	ToolDiscoveryResult
	Wire json.RawMessage `json:"wire"`
}

type ToolDiscoveryItemKind string

const (
	ToolDiscoveryCall   ToolDiscoveryItemKind = "call"
	ToolDiscoveryOutput ToolDiscoveryItemKind = "output"
)

func (ToolDiscoveryItemKind) JSONSchemaEnum() []string {
	return []string{string(ToolDiscoveryCall), string(ToolDiscoveryOutput)}
}

func (t *ToolDiscoveryItem) Clone() *ToolDiscoveryItem {
	if t == nil {
		return nil
	}
	clone := *t
	clone.ToolDiscoveryResult = t.ToolDiscoveryResult.Clone()
	clone.Wire = slices.Clone(t.Wire)
	return &clone
}

// SameProjection compares the portable facts a binding reads from the wire.
// Bindings use it to verify a replay against the original discovery item.
func (t ToolDiscoveryItem) SameProjection(other ToolDiscoveryItem) bool {
	return t.Provider == other.Provider && t.Kind == other.Kind && t.IsError == other.IsError && t.SameDisclosure(&other.ToolDiscoveryResult)
}

func (t ToolDiscoveryItem) Validate() error {
	if t.Provider == "" || !utf8.ValidString(t.Provider) || strings.TrimSpace(t.Provider) != t.Provider || strings.Contains(t.Provider, "/") {
		return fmt.Errorf("%w: tool discovery requires a provider identity", ErrInvalidPart)
	}
	wire := jsontext.Value(t.Wire)
	if wire.Kind() != jsontext.KindBeginObject || !wire.IsValid() {
		return fmt.Errorf("%w: tool discovery replay requires a JSON object", ErrInvalidPart)
	}
	if t.Kind != ToolDiscoveryCall && t.Kind != ToolDiscoveryOutput || t.Kind == ToolDiscoveryCall && t.IsError ||
		(t.Kind == ToolDiscoveryCall || t.IsError) && len(t.Loaded) != 0 {
		return fmt.Errorf("%w: invalid discovery call or result", ErrInvalidPart)
	}
	return t.ToolDiscoveryResult.Validate()
}

// ToolDiscoveryResult discloses exact names in the bound deferred directory.
// An empty result is a completed search with no matches.
type ToolDiscoveryResult struct {
	Loaded []string `json:"loaded,omitzero"`
}

func (t ToolDiscoveryResult) Clone() ToolDiscoveryResult {
	return ToolDiscoveryResult{Loaded: slices.Clone(t.Loaded)}
}

func (t ToolDiscoveryResult) Validate() error {
	seen := make(map[string]struct{}, len(t.Loaded))
	for _, name := range t.Loaded {
		if err := ValidateToolName(name); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidPart, err)
		}
		if _, duplicate := seen[name]; duplicate {
			return fmt.Errorf("%w: tool discovery names %q twice", ErrInvalidPart, name)
		}
		seen[name] = struct{}{}
	}
	return nil
}

// SameDisclosure compares the ordered names disclosed by a completed search.
// A search with no matches is distinct from the absence of a search result.
func (t *ToolDiscoveryResult) SameDisclosure(other *ToolDiscoveryResult) bool {
	if t == nil || other == nil {
		return t == other
	}
	return slices.Equal(t.Loaded, other.Loaded)
}
