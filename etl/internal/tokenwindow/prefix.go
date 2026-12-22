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

// Window carries what one chunk measured into the search for the next: the last
// successful source length sizes the first probe, and the tokens rendering
// added size the first candidate. Both are hints that belong to one split and
// never prove a token count.
type Window struct {
	next     int
	rendered int
}

// Prefix returns a lossless source prefix whose rendered text fits limit tokens.
// Only unchanged text can reuse the probe's exact count. Trimming or adding
// context may change vocabulary boundaries, and counts need not be monotonic.
// Decoding only selects a candidate. An empty result means that every rune
// boundary was checked and no nonempty rendered prefix fits.
// maxWork bounds input bytes passed to render and Encode plus tokens passed to
// Decode; each operation costs at least one unit.
func (w *Window) Prefix(ctx context.Context, codec tokenizer.Tokenizer, source string, limit, maxWork int, render func(string) string) (string, error) {
	search := &prefixSearch{window: w, codec: codec, source: source, limit: limit, render: render, remaining: maxWork}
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
		if len(tokens) < search.budget() && next > end && next <= search.remaining/2 {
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
	window    *Window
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

// budget is the source tokens expected to fit once rendering adds its own.
func (p *prefixSearch) budget() int { return max(1, p.limit-p.window.rendered) }

// measure returns the token count of the rendered candidate. Zero means the
// renderer refused it, and a candidate known to fit is not encoded again.
func (p *prefixSearch) measure(ctx context.Context, candidate, knownFit string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := p.spend(len(candidate)); err != nil {
		return 0, err
	}
	rendered := p.render(candidate)
	if err := ctx.Err(); err != nil || rendered == "" {
		return 0, err
	}
	if rendered == knownFit {
		return p.limit, nil
	}
	measured, err := p.encode(ctx, rendered)
	return len(measured), err
}

func (p *prefixSearch) renderedPrefix(ctx context.Context, probe string, tokens []int) (string, error) {
	prefix, knownFit, count := probe, probe, len(tokens)
	if count > p.limit {
		knownFit, count = "", p.budget()
		decoded, err := p.decodedPrefix(ctx, probe, tokens[:count])
		if err != nil {
			return "", err
		}
		prefix = decoded
	}
	// Every boundary from walked down to searched is measured in turn.
	walked := len(prefix)
	for len(prefix) > p.searched {
		measured, err := p.measure(ctx, prefix, knownFit)
		if err != nil {
			return "", err
		}
		if 0 < measured && measured <= p.limit {
			return prefix, nil
		}
		// Rendering adds about as much to a shorter candidate, so the excess
		// names the next one. Walking there would measure every rune between.
		if excess := measured - p.limit; 0 < excess && excess < count {
			p.window.rendered = measured - count
			count -= excess
			shorter, err := p.decodedPrefix(ctx, probe, tokens[:count])
			if err != nil {
				return "", err
			}
			if p.searched < len(shorter) && len(shorter) < len(prefix) {
				prefix, walked = shorter, len(shorter)
				continue
			}
		}
		_, size := utf8.DecodeLastRuneInString(prefix)
		prefix = prefix[:len(prefix)-size]
	}
	p.searched = max(p.searched, walked)
	return p.scanBoundaries(ctx, len(probe))
}

func (p *prefixSearch) decodedPrefix(ctx context.Context, probe string, tokens []int) (string, error) {
	for count := len(tokens); count > 0; count-- {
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
		measured, err := p.measure(ctx, candidate, "")
		if err != nil {
			return "", err
		}
		if 0 < measured && measured <= p.limit {
			return candidate, nil
		}
	}
	return "", nil
}
