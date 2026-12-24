package jsonschema

import (
	"cmp"
	"encoding/json"
	"maps"
	"math/big"
	"reflect"
	"slices"
	"strconv"
	"strings"

	reflection "github.com/invopop/jsonschema"
)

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

func absorb(owner, member *reflection.Schema) ([]*reflection.Schema, bool) {
	merged, rest := *owner, *member
	remaining := rest.AllOf
	rest.AllOf = nil
	tighterCount(&merged.MinLength, &rest.MinLength, keepLarger)
	tighterCount(&merged.MaxLength, &rest.MaxLength, keepSmaller)
	tighterCount(&merged.MinItems, &rest.MinItems, keepLarger)
	tighterCount(&merged.MaxItems, &rest.MaxItems, keepSmaller)
	absorbed := same(&merged.Type, &rest.Type) &&
		same(&merged.Format, &rest.Format) &&
		same(&merged.Pattern, &rest.Pattern) &&
		same(&merged.MultipleOf, &rest.MultipleOf) &&
		same(&merged.ContentEncoding, &rest.ContentEncoding) &&
		same(&merged.ContentMediaType, &rest.ContentMediaType) &&
		same(&merged.UniqueItems, &rest.UniqueItems) &&
		sameValues(&merged.Enum, &rest.Enum) &&
		tighterNumber(&merged.Minimum, &rest.Minimum, keepLarger) &&
		tighterNumber(&merged.ExclusiveMinimum, &rest.ExclusiveMinimum, keepLarger) &&
		tighterNumber(&merged.Maximum, &rest.Maximum, keepSmaller) &&
		tighterNumber(&merged.ExclusiveMaximum, &rest.ExclusiveMaximum, keepSmaller) &&
		refineProperties(&merged, &rest) &&
		reflect.ValueOf(rest).IsZero()
	if !absorbed {
		return nil, false
	}
	*owner = merged
	return remaining, true
}

func refineProperties(owner, member *reflection.Schema) bool {
	if member.Properties == nil {
		return true
	}
	if owner.Properties == nil {
		return false
	}
	refined := reflection.NewProperties()
	for pair := owner.Properties.Oldest(); pair != nil; pair = pair.Next() {
		refined.Set(pair.Key, pair.Value)
	}
	for pair := member.Properties.Oldest(); pair != nil; pair = pair.Next() {
		declared, exists := refined.Get(pair.Key)
		if !exists || declared.Ref != "" {
			return false
		}
		property := *declared
		property.AllOf = append(slices.Clone(property.AllOf), pair.Value)
		flatten(&property)
		refined.Set(pair.Key, &property)
	}
	owner.Properties, member.Properties = refined, nil
	return true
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

const (
	keepSmaller = -1
	keepLarger  = 1
)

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

func tighterCount(into, from **uint64, keep int) {
	if *from == nil {
		return
	}
	if *into == nil || cmp.Compare(**from, **into) == keep {
		*into = *from
	}
	*from = nil
}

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
