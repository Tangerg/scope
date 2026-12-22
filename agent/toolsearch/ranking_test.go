package toolsearch_test

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/toolsearch"
)

// Score each candidate directly and sort every match. This reference has
// no postings, score windows, or early termination.
func rankAll(candidates []interaction.ToolCandidate, query string, limit int) []string {
	words := func(text string) []string {
		return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
	}
	terms := words(query)
	slices.Sort(terms)
	terms = slices.Compact(terms)
	scores := make(map[string]int)
	var names []string
	for _, candidate := range candidates {
		title, description := words(candidate.Name), words(candidate.Description)
		score := 0
		for _, term := range terms {
			switch {
			case slices.Contains(title, term):
				score += 2
			case slices.Contains(description, term):
				score++
			}
		}
		if score != 0 {
			scores[candidate.Name] = score
			names = append(names, candidate.Name)
		}
	}
	slices.SortFunc(names, func(a, b string) int {
		return cmp.Or(cmp.Compare(scores[b], scores[a]), strings.Compare(a, b))
	})
	return names[:min(limit, len(names))]
}

func FuzzKeywordMatchesFullRanking(f *testing.F) {
	for _, count := range []uint16{0, 1, 7, 127, 128, 129, 256, 529} {
		f.Add(count, uint16(8), []byte{0, 7, 13, 2, 0, 15, 1}, "rain RAIN, météo wind")
		f.Add(count, uint16(512), []byte{4, 0, 2, 8}, "weather 42")
	}
	f.Fuzz(func(t *testing.T, size, bound uint16, pattern []byte, query string) {
		if len(pattern) == 0 || len(query) > 160 {
			return
		}
		candidates := make([]interaction.ToolCandidate, int(size)%640)
		limit := 1 + int(bound)%640
		for i := range candidates {
			flags := pattern[i%len(pattern)]
			name := fmt.Sprintf("tool_%04d", len(candidates)-i)
			if flags&1 != 0 {
				name += "_rain_RAIN"
			}
			if flags&2 != 0 {
				name += "_weather_wind"
			}
			var description string
			if flags&4 != 0 {
				description += "weather MÉTÉO rain"
			}
			if flags&8 != 0 {
				description += " wind 42"
			}
			candidates[i] = interaction.ToolCandidate{Name: name, Description: description}
		}
		directory := exampleValue(interaction.NewToolDirectory(candidates))
		want := rankAll(candidates, query, limit)
		for _, cached := range []bool{false, true} {
			search := exampleValue(toolsearch.NewKeywordSearcher(toolsearch.KeywordSearcherConfig{Limit: limit, CacheIndex: cached}))
			got, err := search.Search(t.Context(), query, directory)
			if err != nil || !slices.Equal(got, want) {
				t.Fatalf("cache=%v size=%d limit=%d query=%q: got %v, want %v, error %v", cached, len(candidates), limit, query, got, want, err)
			}
		}
	})
}

func BenchmarkKeywordDirectory(b *testing.B) {
	for _, count := range []int{8, 4096, 16384} {
		candidates := make([]interaction.ToolCandidate, count)
		for i := range candidates {
			candidates[i] = interaction.ToolCandidate{Name: fmt.Sprintf("tool_%05d", i), Description: "Read a local record"}
		}
		candidates[count-1].Description = "Find the weather forecast"
		directory := exampleValue(interaction.NewToolDirectory(candidates))
		search := exampleValue(toolsearch.NewKeywordSearcher(toolsearch.KeywordSearcherConfig{CacheIndex: true}))
		exampleValue(search.Search(b.Context(), "weather", directory))
		for _, test := range []struct {
			query string
			want  int
		}{{"weather", 1}, {"local record", min(8, count-1)}} {
			b.Run(fmt.Sprintf("%d/%s", count, test.query), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					hits, err := search.Search(b.Context(), test.query, directory)
					if err != nil || len(hits) != test.want {
						b.Fatal(hits, err)
					}
				}
			})
		}
	}
}
