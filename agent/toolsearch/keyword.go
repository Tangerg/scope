package toolsearch

import (
	"cmp"
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/metering"
)

const keywordDefaultLimit = 8

type KeywordConfig struct {
	// Limit caps returned tools. Zero uses eight.
	Limit      int
	CacheIndex bool
}

// Keyword ranks exact word matches with name matches weighted above
// description matches. Equal scores are ordered by exact tool name.
type Keyword struct {
	limit int
	cache *keywordIndex
}

func NewKeyword(config KeywordConfig) (Keyword, error) {
	if config.Limit < 0 {
		return Keyword{}, fmt.Errorf("toolsearch: limit must be nonnegative")
	}
	searcher := Keyword{limit: config.Limit}
	if config.CacheIndex {
		searcher.cache = new(keywordIndex)
	}
	return searcher, nil
}

var _ interaction.ToolSearcher = Keyword{}

func (k Keyword) Search(ctx context.Context, query string, candidates []interaction.ToolCandidate) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	terms := words(query)
	results := make([]keywordHit, 0, len(candidates))
	indexed, err := k.index(ctx, candidates)
	if err != nil {
		return nil, err
	}
	for _, candidate := range indexed {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		score := 0
		for term := range terms {
			if _, found := candidate.names[term]; found {
				score += 2
			} else if _, found := candidate.descriptions[term]; found {
				score++
			}
		}
		if score > 0 {
			results = append(results, keywordHit{name: candidate.name, score: score})
		}
	}
	slices.SortFunc(results, func(a, b keywordHit) int {
		if order := cmp.Compare(b.score, a.score); order != 0 {
			return order
		}
		return strings.Compare(a.name, b.name)
	})
	names := make([]string, min(len(results), cmp.Or(k.limit, keywordDefaultLimit)))
	for i := range names {
		names[i] = results[i].name
	}
	return names, metering.Record(ctx, metering.Receipt{ID: rand.Text(), Source: metering.ToolSearch, Tokens: &chat.Usage{}})
}

// ClearIndex evicts only the search projection. Committed disclosures live
// in the Interaction transcript and remain available under its context policy.
func (k Keyword) ClearIndex() {
	if k.cache == nil {
		return
	}
	k.cache.mu.Lock()
	defer k.cache.mu.Unlock()
	k.cache.candidates, k.cache.entries = nil, nil
}

type keywordIndex struct {
	mu         sync.Mutex
	candidates []interaction.ToolCandidate
	entries    []indexedCandidate
}

type indexedCandidate struct {
	name                string
	names, descriptions map[string]struct{}
}

func (k Keyword) index(ctx context.Context, candidates []interaction.ToolCandidate) ([]indexedCandidate, error) {
	if k.cache != nil {
		k.cache.mu.Lock()
		defer k.cache.mu.Unlock()
		if slices.Equal(candidates, k.cache.candidates) {
			return k.cache.entries, nil
		}
	}
	index := make([]indexedCandidate, len(candidates))
	for i, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		index[i] = indexedCandidate{name: candidate.Name, names: words(candidate.Name), descriptions: words(candidate.Description)}
	}
	if k.cache != nil {
		k.cache.candidates, k.cache.entries = slices.Clone(candidates), index
	}
	return index, nil
}

type keywordHit struct {
	name  string
	score int
}

func words(text string) map[string]struct{} {
	words := make(map[string]struct{})
	for _, term := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}) {
		words[term] = struct{}{}
	}
	return words
}
