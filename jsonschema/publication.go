package jsonschema

import (
	"encoding/json"
	"maps"
	"math/big"
	"reflect"
	"slices"
	"strconv"
	"strings"

	reflection "github.com/invopop/jsonschema"
)

// publish turns the derived tree into the published document: keyword
// overlays fold into their owners, definitions the root never reaches are
// dropped, and the rest are named after their Go types. Every step preserves
// the set of valid instances.
func (d *derivation) publish(root *reflection.Schema) *reflection.Schema {
	nodes, reached := d.reach(root)
	for _, node := range nodes {
		flatten(node)
	}
	labels := definitionLabels(reached, d.sources)
	for _, node := range nodes {
		if name, local := strings.CutPrefix(node.Ref, definitionPrefix); local {
			node.Ref = definitionPrefix + labels[name]
		}
	}
	root.Definitions = nil
	if len(reached) > 0 {
		root.Definitions = make(reflection.Definitions, len(reached))
		for _, name := range reached {
			root.Definitions[labels[name]] = d.definitions[name]
		}
	}
	root.Version = reflection.Version
	return root
}

// reach lists every schema node reachable from root, following references
// into the derivation's definitions, and the definitions it entered.
func (d *derivation) reach(root *reflection.Schema) ([]*reflection.Schema, []string) {
	var nodes []*reflection.Schema
	var reached []string
	visited := make(map[*reflection.Schema]struct{})
	entered := make(map[string]struct{})
	var visit func(*reflection.Schema)
	visit = func(node *reflection.Schema) {
		// The reflector shares its boolean schemas across concurrent
		// derivations. These leaves have no owned definitions to rewrite.
		if node == nil || node == reflection.FalseSchema || node == reflection.TrueSchema {
			return
		}
		if _, seen := visited[node]; seen {
			return
		}
		visited[node] = struct{}{}
		nodes = append(nodes, node)
		if name, local := strings.CutPrefix(node.Ref, definitionPrefix); local {
			if _, seen := entered[name]; !seen {
				entered[name] = struct{}{}
				reached = append(reached, name)
				visit(d.definitions[name])
			}
		}
		for _, child := range subschemas(node) {
			visit(child)
		}
	}
	visit(root)
	return nodes, reached
}

func subschemas(node *reflection.Schema) []*reflection.Schema {
	children := slices.Concat(node.AllOf, node.AnyOf, node.OneOf, node.PrefixItems)
	children = append(children, node.Not, node.If, node.Then, node.Else, node.Items, node.Contains,
		node.AdditionalProperties, node.PropertyNames, node.ContentSchema)
	if node.Properties != nil {
		for pair := node.Properties.Oldest(); pair != nil; pair = pair.Next() {
			children = append(children, pair.Value)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(node.PatternProperties)) {
		children = append(children, node.PatternProperties[key])
	}
	for _, key := range slices.Sorted(maps.Keys(node.DependentSchemas)) {
		children = append(children, node.DependentSchemas[key])
	}
	for _, key := range slices.Sorted(maps.Keys(node.Definitions)) {
		children = append(children, node.Definitions[key])
	}
	return children
}

// flatten folds each allOf member made only of independent assertions into
// its owner. Machine bounds, byte encodings and owned vocabularies are derived
// as such members so that field tags can only narrow them.
func flatten(node *reflection.Schema) {
	pending := node.AllOf
	var kept []*reflection.Schema
	for len(pending) > 0 {
		member := pending[0]
		pending = pending[1:]
		if remaining, absorbed := absorb(node, member); absorbed {
			pending = append(pending, remaining...)
			continue
		}
		kept = append(kept, member)
	}
	node.AllOf = kept
}

// absorb merges member into owner when the intersection is expressible
// without allOf: keywords absent from owner move, equal keywords collapse and
// bounds keep the tighter limit. It returns the member's own allOf, which
// still applies to owner.
func absorb(owner, member *reflection.Schema) ([]*reflection.Schema, bool) {
	merged, rest := *owner, *member
	remaining := rest.AllOf
	rest.AllOf = nil
	absorbed := same(&merged.Type, &rest.Type) &&
		same(&merged.Format, &rest.Format) &&
		same(&merged.Pattern, &rest.Pattern) &&
		same(&merged.MultipleOf, &rest.MultipleOf) &&
		same(&merged.ContentEncoding, &rest.ContentEncoding) &&
		same(&merged.ContentMediaType, &rest.ContentMediaType) &&
		same(&merged.UniqueItems, &rest.UniqueItems) &&
		sameValues(&merged.Enum, &rest.Enum) &&
		tighterNumber(&merged.Minimum, &rest.Minimum, 1) &&
		tighterNumber(&merged.ExclusiveMinimum, &rest.ExclusiveMinimum, 1) &&
		tighterNumber(&merged.Maximum, &rest.Maximum, -1) &&
		tighterNumber(&merged.ExclusiveMaximum, &rest.ExclusiveMaximum, -1) &&
		tighterCount(&merged.MinLength, &rest.MinLength, 1) &&
		tighterCount(&merged.MaxLength, &rest.MaxLength, -1) &&
		tighterCount(&merged.MinItems, &rest.MinItems, 1) &&
		tighterCount(&merged.MaxItems, &rest.MaxItems, -1) &&
		reflect.ValueOf(rest).IsZero()
	if !absorbed {
		return nil, false
	}
	*owner = merged
	return remaining, true
}

func same[T comparable](into, from *T) bool {
	var zero T
	switch {
	case *from == zero:
	case *into == zero || *into == *from:
		*into = *from
	default:
		return false
	}
	*from = zero
	return true
}

func sameValues(into, from *[]any) bool {
	switch {
	case len(*from) == 0:
	case len(*into) == 0 || reflect.DeepEqual(*into, *from):
		*into = *from
	default:
		return false
	}
	*from = nil
	return true
}

// tighterNumber keeps the bound that compares as keep against the other:
// 1 keeps the larger lower bound, -1 the smaller upper bound.
func tighterNumber(into, from *json.Number, keep int) bool {
	if *from == "" {
		return true
	}
	if *into != "" {
		current, currentOK := new(big.Rat).SetString(string(*into))
		candidate, candidateOK := new(big.Rat).SetString(string(*from))
		if !currentOK || !candidateOK {
			return false
		}
		if candidate.Cmp(current) != keep {
			*from = ""
			return true
		}
	}
	*into, *from = *from, ""
	return true
}

func tighterCount(into, from **uint64, keep int) bool {
	if *from == nil {
		return true
	}
	if *into == nil || compareCount(**from, **into) == keep {
		*into = *from
	}
	*from = nil
	return true
}

func compareCount(left, right uint64) int {
	switch {
	case left > right:
		return 1
	case left < right:
		return -1
	default:
		return 0
	}
}

// definitionLabels names each definition by its Go type name, qualified by
// trailing package path elements only as far as needed to keep the names
// distinct within one document. Labels are single JSON Pointer tokens and
// valid URI fragment characters.
func definitionLabels(names []string, sources map[string]reflect.Type) map[string]string {
	type candidate struct {
		elements []string
		name     string
		depth    int
	}
	candidates := make(map[string]*candidate, len(names))
	for _, name := range names {
		source := sources[name]
		candidates[name] = &candidate{
			elements: strings.Split(source.PkgPath(), "/"),
			name:     shortTypeName(source.Name()),
		}
	}
	label := func(c *candidate) string {
		parts := append(slices.Clone(c.elements[len(c.elements)-c.depth:]), c.name)
		return sanitizeLabel(strings.Join(parts, "."))
	}
	for qualified := true; qualified; {
		qualified = false
		counts := make(map[string]int, len(candidates))
		for _, c := range candidates {
			counts[label(c)]++
		}
		for _, c := range candidates {
			if counts[label(c)] > 1 && c.depth < len(c.elements) {
				c.depth++
				qualified = true
			}
		}
	}
	labels := make(map[string]string, len(candidates))
	claimed := make(map[string]struct{}, len(candidates))
	for _, name := range slices.Sorted(maps.Keys(candidates)) {
		preferred := label(candidates[name])
		chosen := preferred
		for suffix := 2; ; suffix++ {
			if _, taken := claimed[chosen]; !taken {
				break
			}
			chosen = preferred + "_" + strconv.Itoa(suffix)
		}
		claimed[chosen] = struct{}{}
		labels[name] = chosen
	}
	return labels
}

// shortTypeName drops the import paths an instantiated generic name spells
// out for its type arguments.
func shortTypeName(name string) string {
	var short strings.Builder
	start := 0
	for index, char := range name {
		if strings.ContainsRune("[], *", char) {
			short.WriteString(lastPathElement(name[start:index]))
			short.WriteRune(char)
			start = index + 1
		}
	}
	short.WriteString(lastPathElement(name[start:]))
	return short.String()
}

func lastPathElement(path string) string {
	return path[strings.LastIndexByte(path, '/')+1:]
}

func sanitizeLabel(label string) string {
	var sanitized strings.Builder
	separated := false
	for _, char := range label {
		if char == '_' || char == '.' || char == '-' || char >= '0' && char <= '9' || char >= 'A' && char <= 'Z' || char >= 'a' && char <= 'z' {
			sanitized.WriteRune(char)
			separated = false
			continue
		}
		if !separated {
			sanitized.WriteByte('_')
			separated = true
		}
	}
	return strings.TrimRight(sanitized.String(), "_")
}
