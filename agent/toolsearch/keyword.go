package toolsearch

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"unicode"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/core/metering"
)

type KeywordSearcherConfig struct {
	// Limit caps returned tools. Zero uses eight.
	Limit      int
	CacheIndex bool
}

// KeywordSearcher ranks exact word matches with name matches weighted above
// description matches. Equal scores are ordered by exact tool name.
type KeywordSearcher struct {
	limit int
	cache *directoryIndex[keywordIndex]
}

func NewKeywordSearcher(config KeywordSearcherConfig) (KeywordSearcher, error) {
	if config.Limit < 0 {
		return KeywordSearcher{}, fmt.Errorf("toolsearch: limit must be nonnegative")
	}
	searcher := KeywordSearcher{limit: config.Limit}
	if config.CacheIndex {
		searcher.cache = newDirectoryIndex[keywordIndex]()
	}
	return searcher, nil
}

var _ interaction.ToolSearcher = KeywordSearcher{}

func (k KeywordSearcher) Search(ctx context.Context, query string, directory interaction.ToolDirectory) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	terms := make(map[string]struct{})
	for term := range strings.FieldsFuncSeq(strings.ToLower(query), isWordSeparator) {
		terms[term] = struct{}{}
	}
	index, err := k.cache.load(ctx, directory, func(ctx context.Context, directory interaction.ToolDirectory) (keywordIndex, error) {
		// A one-shot search only needs postings for the requested terms.
		var filter map[string]struct{}
		if k.cache == nil {
			filter = terms
		}
		return indexKeywords(ctx, directory, filter)
	})
	if err != nil {
		return nil, err
	}
	names, err := index.rank(ctx, directory, terms, cmp.Or(k.limit, defaultSearchLimit))
	if err != nil {
		return nil, err
	}
	return names, metering.FromContext(ctx).RecordLocal(metering.ToolSearch)
}

// ClearIndex evicts only the search projection. Committed disclosures live
// in the Interaction transcript and remain available under its context policy.
func (k KeywordSearcher) ClearIndex() {
	k.cache.clear()
}

const nameWeight, descriptionWeight = 2, 1

type posting struct {
	candidate int
	weight    int
}

type keywordIndex map[string][]posting

func indexKeywords(ctx context.Context, directory interaction.ToolDirectory, filter map[string]struct{}) (keywordIndex, error) {
	index := make(keywordIndex)
	for i := range directory.Len() {
		candidate := directory.At(i)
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
	for word := range strings.FieldsFuncSeq(strings.ToLower(text), isWordSeparator) {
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

func (k keywordIndex) rank(ctx context.Context, directory interaction.ToolDirectory, terms map[string]struct{}, limit int) ([]string, error) {
	// Keep the cursors for a one- or two-word query on the stack.
	lists := make([][]posting, 0, 2)
	next := directory.Len()
	for term := range terms {
		if hits := k[term]; len(hits) > 0 {
			lists = append(lists, hits)
			next = min(next, hits[0].candidate)
		}
	}
	if len(lists) == 0 {
		return []string{}, ctx.Err()
	}
	// Posting lists follow the directory's name order. Score one bounded
	// window at a time, skipping ranges that have no hits. Ties are already
	// in order so no score needs more than the first limit names.
	buckets := make([][]string, nameWeight*len(lists)+1)
	for next < directory.Len() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var scores [128]int
		base, width := next, 0
		next = directory.Len()
		for i, list := range lists {
			for len(list) != 0 {
				hit := list[0]
				offset := hit.candidate - base
				if offset >= len(scores) {
					next = min(next, hit.candidate)
					break
				}
				scores[offset] += hit.weight
				width = max(width, offset+1)
				list = list[1:]
			}
			lists[i] = list
		}
		for offset, score := range scores[:width] {
			if score == 0 || len(buckets[score]) == limit {
				continue
			}
			if buckets[score] == nil {
				buckets[score] = make([]string, 0, min(limit, width-offset))
			}
			buckets[score] = append(buckets[score], directory.At(base+offset).Name)
		}
		if best := buckets[len(buckets)-1]; len(best) == limit {
			return best, ctx.Err()
		}
	}
	var names []string
	for i := len(buckets) - 1; i > 0 && len(names) < limit; i-- {
		if len(names) == 0 {
			names = buckets[i]
		} else {
			names = append(names, buckets[i][:min(limit-len(names), len(buckets[i]))]...)
		}
	}
	return names, ctx.Err()
}

func isWordSeparator(r rune) bool {
	return !unicode.IsLetter(r) && !unicode.IsNumber(r)
}
