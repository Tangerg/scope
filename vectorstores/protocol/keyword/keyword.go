package keyword

import (
	"encoding/base64"
	"slices"

	"github.com/Tangerg/scope/core/metadata"
)

const (
	presencePrefix = "p:"
	stringPrefix   = "s:"
	separator      = ":"
	formatTerm     = "terms"
)

// Presence returns the term of a top-level key whose value is not null.
func Presence(key string) string { return presencePrefix + encode(key) }

// String returns the term of a top-level key whose value is the string value.
func String(key, value string) string { return stringPrefix + encode(key) + separator + encode(value) }

func encode(text string) string { return base64.RawURLEncoding.EncodeToString([]byte(text)) }

// Project returns the sorted terms of facts: a [Presence] for every value that
// is not null, and a [String] for every string. The result is never empty.
func Project(facts metadata.Map) ([]string, error) {
	values, err := facts.Values()
	if err != nil {
		return nil, err
	}
	terms := []string{formatTerm}
	for k, v := range values {
		if v != nil {
			terms = append(terms, Presence(k))
		}
		if str, ok := v.(string); ok {
			terms = append(terms, String(k, str))
		}
	}
	slices.Sort(terms)
	return terms, nil
}
