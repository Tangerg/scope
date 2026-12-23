package interaction

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/chat"
)

// ToolCandidate is the read-only search projection of one deferred entry.
// Name is the exact name an Interaction offers the model for that tool.
type ToolCandidate struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// ToolDirectory is an immutable search scope in exact model-name order.
// It contains no tool bindings or schemas. The zero value is empty.
type ToolDirectory struct {
	entries []ToolCandidate
}

// NewToolDirectory snapshots a standalone directory. A ToolSet supplies its
// own directory to its searcher, using only the deferred entries it bound.
func NewToolDirectory(candidates []ToolCandidate) (ToolDirectory, error) {
	directory := sortedToolDirectory(slices.Clone(candidates))
	for i, candidate := range directory.entries {
		if err := chat.ValidateToolName(candidate.Name); err != nil {
			return ToolDirectory{}, err
		}
		if !utf8.ValidString(candidate.Description) {
			return ToolDirectory{}, fmt.Errorf("interaction: invalid description for tool %q", candidate.Name)
		}
		if i != 0 && directory.entries[i-1].Name == candidate.Name {
			return ToolDirectory{}, fmt.Errorf("interaction: duplicate tool name %q", candidate.Name)
		}
	}
	return directory, nil
}

func sortedToolDirectory(owned []ToolCandidate) ToolDirectory {
	slices.SortFunc(owned, func(a, b ToolCandidate) int { return strings.Compare(a.Name, b.Name) })
	return ToolDirectory{entries: owned}
}

func (t ToolDirectory) Len() int { return len(t.entries) }

// At returns a detached value. The index must be in [0, Len).
func (t ToolDirectory) At(index int) ToolCandidate { return t.entries[index] }

func (t ToolDirectory) Lookup(name string) (ToolCandidate, bool) {
	index, found := slices.BinarySearchFunc(t.entries, name, func(c ToolCandidate, name string) int { return strings.Compare(c.Name, name) })
	if !found {
		return ToolCandidate{}, false
	}
	return t.entries[index], true
}

// Equal compares names and descriptions. Reusing an immutable directory
// lets its cached projections establish equality without reading the entries.
func (t ToolDirectory) Equal(other ToolDirectory) bool {
	return len(t.entries) == len(other.entries) && (len(t.entries) == 0 || &t.entries[0] == &other.entries[0] || slices.Equal(t.entries, other.entries))
}
