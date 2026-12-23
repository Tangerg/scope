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
	// ToolSearchName is the name of the tool with which a model searches the
	// deferred tools. ToolDiscoveryClient requires an eager tool of this name,
	// and ToolDiscoveryHosted forbids one.
	ToolSearchName = "tool_search"
)

func (ToolDiscoveryMode) JSONSchemaEnum() []string {
	return []string{string(ToolDiscoveryHosted), string(ToolDiscoveryClient)}
}

// ToolDiscoverySupport is implemented by a model whose provider offers native
// tool discovery.
type ToolDiscoverySupport interface {
	SupportsToolDiscovery(mode ToolDiscoveryMode) bool
}

// ToolDiscovery adds the tools a model must search for before it can call them,
// in addition to those in Request.Tools. Groups may name tools of both kinds.
type ToolDiscovery struct {
	Mode     ToolDiscoveryMode `json:"mode"`
	Deferred []tool.Definition `json:"deferred" jsonschema:"minItems=1"`
	Groups   []ToolGroup       `json:"groups,omitzero"`
}

type ToolGroup struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Tools       []string `json:"tools" jsonschema:"minItems=1"`
	// Aliases maps the name of a member to its name inside the group.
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

// ValidateFor checks the deferred definitions together with eager. A nil
// receiver checks eager alone.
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

// ToolDiscoveryItem is a discovery call or its output, at the position the
// provider gave it. Wire is the native JSON to replay.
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

// ToolDiscoveryResult names the deferred tools a search disclosed. An empty
// result is a search without matches.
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

// SameDisclosure reports whether both results disclose the same names in the
// same order. A nil result differs from an empty one.
func (t *ToolDiscoveryResult) SameDisclosure(other *ToolDiscoveryResult) bool {
	if t == nil || other == nil {
		return t == other
	}
	return slices.Equal(t.Loaded, other.Loaded)
}
