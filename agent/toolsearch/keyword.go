package toolsearch

import (
	"cmp"
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/core/metering"
)

type KeywordConfig struct {
	// Limit caps returned tools. Zero uses eight.
	Limit      int
	CacheIndex bool
}

// Keyword ranks exact word matches with name matches weighted above
// description matches. Equal scores are ordered by exact tool name.
type Keyword struct {
	limit int
	cache *directoryIndex[keywordIndex]
}

func NewKeyword(config KeywordConfig) (Keyword, error) {
	if config.Limit < 0 {
		return Keyword{}, fmt.Errorf("toolsearch: limit must be nonnegative")
	}
	searcher := Keyword{limit: config.Limit}
	if config.CacheIndex {
		searcher.cache = newDirectoryIndex[keywordIndex]()
	}
	return searcher, nil
}

var _ interaction.ToolSearcher = Keyword{}

func (k Keyword) Search(ctx context.Context, query string, candidates []interaction.ToolCandidate) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	terms := make(map[string]struct{})
	for term := range strings.FieldsFuncSeq(strings.ToLower(query), wordSeparator) {
		terms[term] = struct{}{}
	}
	index, err := k.cache.load(ctx, candidates, func(ctx context.Context, candidates []interaction.ToolCandidate) (keywordIndex, error) {
		// A one-shot search only needs postings for the requested terms.
		var filter map[string]struct{}
		if k.cache == nil {
			filter = terms
		}
		return indexKeywords(ctx, candidates, filter)
	})
	if err != nil {
		return nil, err
	}
	names, err := index.rank(ctx, candidates, terms, cmp.Or(k.limit, defaultSearchLimit))
	if err != nil {
		return nil, err
	}
	return names, metering.Record(ctx, metering.Receipt{ID: rand.Text(), Source: metering.ToolSearch, Counts: metering.Counts{Input: metering.Reported(0), Output: metering.Reported(0)}})
}

// ClearIndex evicts only the search projection. Committed disclosures live
// in the Interaction transcript and remain available under its context policy.
func (k Keyword) ClearIndex() {
	k.cache.clear()
}

type posting struct {
	candidate int
	weight    int
}

type keywordIndex map[string][]posting

func indexKeywords(ctx context.Context, candidates []interaction.ToolCandidate, filter map[string]struct{}) (keywordIndex, error) {
	const nameWeight, descriptionWeight = 2, 1
	index := make(keywordIndex)
	for i, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		index.add(i, candidate.Name, nameWeight, filter)
		index.add(i, candidate.Description, descriptionWeight, filter)
	}
	return index, nil
}

// Each tool contributes at most once per term. Visit its name first so a
// description containing the same word cannot boost or replace that weight.
func (k keywordIndex) add(candidate int, text string, weight int, filter map[string]struct{}) {
	for word := range strings.FieldsFuncSeq(strings.ToLower(text), wordSeparator) {
		if _, wanted := filter[word]; filter != nil && !wanted {
			continue
		}
		hits := k[word]
		if len(hits) > 0 && hits[len(hits)-1].candidate == candidate {
			continue
		}
		k[word] = append(hits, posting{candidate: candidate, weight: weight})
	}
}

func (k keywordIndex) rank(ctx context.Context, candidates []interaction.ToolCandidate, terms map[string]struct{}, limit int) ([]string, error) {
	var scores, matches []int
	for term := range terms {
		hits := k[term]
		if len(hits) == 0 {
			continue
		}
		if scores == nil {
			scores = make([]int, len(candidates))
			matches = make([]int, 0, len(hits))
		}
		for _, hit := range hits {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if scores[hit.candidate] == 0 {
				matches = append(matches, hit.candidate)
			}
			scores[hit.candidate] += hit.weight
		}
	}
	slices.SortFunc(matches, func(a, b int) int {
		if order := cmp.Compare(scores[b], scores[a]); order != 0 {
			return order
		}
		return strings.Compare(candidates[a].Name, candidates[b].Name)
	})
	names := make([]string, min(len(matches), limit))
	for i := range names {
		names[i] = candidates[matches[i]].Name
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return names, nil
}

func wordSeparator(r rune) bool {
	return !unicode.IsLetter(r) && !unicode.IsNumber(r)
}
