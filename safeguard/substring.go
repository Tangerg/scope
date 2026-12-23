package safeguard

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/cases"
)

// SubstringMatcherConfig names the Terms to block. They match under Unicode
// case folding, in which ß equals ss, unless CaseSensitive is set. The text is
// not normalized, and characters that only look alike differ. HideMatch keeps
// the matched term out of [Block] and [UnsafeError].
type SubstringMatcherConfig struct {
	Terms         []string
	CaseSensitive bool
	HideMatch     bool
}

// SubstringMatcher blocks a text that contains one of its terms and reports the
// first of them in declaration order. Space around a term is ignored. It is
// safe for concurrent use.
type SubstringMatcher struct {
	terms         []substringTerm
	caseSensitive bool
	overlapBytes  int
}

type substringTerm struct {
	display string
	match   string
}

func NewSubstringMatcher(config SubstringMatcherConfig) (*SubstringMatcher, error) {
	cleaned := make([]substringTerm, 0, len(config.Terms))
	seen := make(map[string]struct{}, len(config.Terms))
	longest := 0
	for _, term := range config.Terms {
		display := strings.TrimSpace(term)
		if display == "" {
			continue
		}
		match := display
		if !config.CaseSensitive {
			match = foldText(match)
		}
		if _, duplicate := seen[match]; duplicate {
			continue
		}
		seen[match] = struct{}{}
		if config.HideMatch {
			display = ""
		}
		cleaned = append(cleaned, substringTerm{display: display, match: match})
		longest = max(longest, len(match))
	}
	if len(cleaned) == 0 {
		return nil, fmt.Errorf("%w: at least one non-empty substring is required", ErrInvalidSubstringConfig)
	}
	return &SubstringMatcher{terms: cleaned, caseSensitive: config.CaseSensitive, overlapBytes: longest - 1}, nil
}

func foldText(text string) string {
	for i := 0; i < len(text); i++ {
		if text[i] >= utf8.RuneSelf {
			return cases.Fold().String(text)
		}
	}
	return strings.ToLower(text)
}

func (s *SubstringMatcher) Match(ctx context.Context, text string) (Match, error) {
	return s.NewScan().Add(ctx, text)
}

func (s *SubstringMatcher) NewScan() Scan {
	return &substringScan{matcher: s}
}

func (s *SubstringMatcher) matchText(text string) Match {
	for _, term := range s.terms {
		if !strings.Contains(text, term.match) {
			continue
		}
		return Match{Term: term.display, Found: true}
	}
	return Match{}
}

type substringScan struct {
	matcher *SubstringMatcher
	tail    string
	match   Match
}

func (s *substringScan) Add(ctx context.Context, fragment string) (Match, error) {
	if err := ctx.Err(); err != nil {
		return Match{}, err
	}
	if s.match.Found || fragment == "" {
		return s.match, nil
	}
	if !s.matcher.caseSensitive {
		fragment = foldText(fragment)
	}
	text := s.tail + fragment
	s.match = s.matcher.matchText(text)
	s.tail = strings.Clone(text[max(0, len(text)-s.matcher.overlapBytes):])
	return s.match, nil
}
