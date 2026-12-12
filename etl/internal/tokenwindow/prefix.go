// Package tokenwindow preserves source text when vocabulary tokens split UTF-8.
package tokenwindow

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/tokenizer"
)

// A little lookahead lets even a one-token window see a multi-byte merge.
// This covers the bundled vocabularies without imposing a token length limit.
const mergeLookahead = 128

// ErrSearchBudgetExceeded means the search stopped without proving absence.
// etl exports this value as its own sentinel, so callers match one error.
var ErrSearchBudgetExceeded = errors.New("etl: token window search budget exceeded")

// Window uses the last successful source length to size the first probe of
// the next chunk. The hint belongs to one split and never proves a token count.
type Window struct {
	next int
}

// Prefix returns a lossless source prefix whose rendered text fits limit tokens.
// Only unchanged text can reuse the probe's exact count. Trimming or adding
// context may change vocabulary boundaries, and counts need not be monotonic.
// Decoding only selects a candidate. An empty result means that every rune
// boundary was checked and no nonempty rendered prefix fits.
// maxWork bounds input bytes passed to render and Encode plus tokens passed to
// Decode; each operation costs at least one unit.
func (w *Window) Prefix(ctx context.Context, codec tokenizer.Tokenizer, source string, limit, maxWork int, render func(string) string) (string, error) {
	search := &prefixSearch{codec: codec, source: source, limit: limit, render: render, remaining: maxWork}
	// Leave room for decoding, rendering and measuring a changed candidate.
	lookahead := min(mergeLookahead, maxWork/4)
	initial := max(1, lookahead, min(max(limit, w.next), maxWork/2))
	for end := min(len(source), initial); ; {
		end = search.runeBoundary(end)
		probe := source[:end]
		tokens, err := search.encode(ctx, probe)
		if err != nil {
			return "", err
		}
		// A larger probe must still leave enough work to render it.
		next := end + min(end, len(source)-end)
		if len(tokens) < limit && next > end && next <= search.remaining/2 {
			end = next
			continue
		}
		prefix, err := search.renderedPrefix(ctx, probe, tokens)
		if err != nil {
			return "", err
		}
		if prefix != "" {
			w.next = len(prefix)
			if w.next > limit {
				w.next += min(lookahead, len(source)-w.next)
			}
			return prefix, nil
		}
		if next == end {
			return "", nil
		}
		end = next
	}
}

type prefixSearch struct {
	codec     tokenizer.Tokenizer
	source    string
	limit     int
	render    func(string) string
	remaining int
	// searched is the source offset below which every rune boundary has been
	// measured, so growing the probe never repeats the exhaustive scan.
	searched int
}

func (p *prefixSearch) spend(work int) error {
	work = max(1, work)
	if work > p.remaining {
		return ErrSearchBudgetExceeded
	}
	p.remaining -= work
	return nil
}

func (p *prefixSearch) encode(ctx context.Context, text string) ([]int, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := p.spend(len(text)); err != nil {
		return nil, err
	}
	tokens, err := p.codec.Encode(ctx, text)
	if err != nil {
		return nil, err
	}
	return tokens, ctx.Err()
}

func (p *prefixSearch) runeBoundary(end int) int {
	for end < len(p.source) && !utf8.RuneStart(p.source[end]) {
		end++
	}
	return end
}

// fits reports whether candidate renders to nonempty text within the limit.
func (p *prefixSearch) fits(ctx context.Context, candidate, knownFit string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := p.spend(len(candidate)); err != nil {
		return false, err
	}
	rendered := p.render(candidate)
	if err := ctx.Err(); err != nil || rendered == "" {
		return false, err
	}
	if rendered == knownFit {
		return true, nil
	}
	measured, err := p.encode(ctx, rendered)
	if err != nil {
		return false, err
	}
	return len(measured) <= p.limit, nil
}

func (p *prefixSearch) renderedPrefix(ctx context.Context, probe string, tokens []int) (string, error) {
	prefix := probe
	var knownFit string
	if len(tokens) <= p.limit {
		knownFit = probe
	} else {
		decoded, err := p.decodedPrefix(ctx, probe, tokens)
		if err != nil {
			return "", err
		}
		prefix = decoded
	}
	end := len(prefix)
	for len(prefix) > p.searched {
		fits, err := p.fits(ctx, prefix, knownFit)
		if err != nil {
			return "", err
		}
		if fits {
			return prefix, nil
		}
		_, size := utf8.DecodeLastRuneInString(prefix)
		prefix = prefix[:len(prefix)-size]
	}
	p.searched = max(p.searched, end)
	return p.scanBoundaries(ctx, len(probe))
}

func (p *prefixSearch) decodedPrefix(ctx context.Context, probe string, tokens []int) (string, error) {
	for count := p.limit; count > 0; count-- {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if err := p.spend(count); err != nil {
			return "", err
		}
		decoded, err := p.codec.Decode(ctx, tokens[:count])
		if err != nil {
			return "", err
		}
		if decoded != "" && utf8.ValidString(decoded) && strings.HasPrefix(probe, decoded) {
			return decoded, nil
		}
	}
	return "", nil
}

func (p *prefixSearch) scanBoundaries(ctx context.Context, end int) (string, error) {
	for p.searched < end {
		_, size := utf8.DecodeRuneInString(p.source[p.searched:])
		p.searched += size
		candidate := p.source[:p.searched]
		fits, err := p.fits(ctx, candidate, "")
		if err != nil {
			return "", err
		}
		if fits {
			return candidate, nil
		}
	}
	return "", nil
}
