// Package tokenwindow finds a long prefix of a text that fits a token limit once
// it is rendered, and bounds the work that the search may do.
package tokenwindow

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/tokenizer"
)

const mergeLookahead = 128

var ErrSearchBudgetExceeded = errors.New("etl: token window search budget exceeded")

type Window struct {
	probeSize       int
	renderingTokens int
}

func (w *Window) Prefix(ctx context.Context, codec tokenizer.Tokenizer, source string, limit, maxWork int, render func(string) string) (string, error) {
	search := &prefixSearch{window: w, codec: codec, source: source, limit: limit, render: render, remaining: maxWork}
	lookahead := min(mergeLookahead, maxWork/4)
	initial := max(1, lookahead, min(max(limit, w.probeSize), maxWork/2))
	for end := min(len(source), initial); ; {
		end = search.runeBoundary(end)
		probe := source[:end]
		tokens, err := search.encode(ctx, probe)
		if err != nil {
			return "", err
		}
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
			w.probeSize = len(prefix)
			if w.probeSize > limit {
				w.probeSize += min(lookahead, len(source)-w.probeSize)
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
	searched  int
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
		return nil, fmt.Errorf("etl: encode token window: %w", err)
	}
	return tokens, ctx.Err()
}

func (p *prefixSearch) runeBoundary(end int) int {
	for end < len(p.source) && !utf8.RuneStart(p.source[end]) {
		end++
	}
	return end
}

func (p *prefixSearch) budget() int { return max(1, p.limit-p.window.renderingTokens) }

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
	walked := len(prefix)
	for len(prefix) > p.searched {
		measured, err := p.measure(ctx, prefix, knownFit)
		if err != nil {
			return "", err
		}
		if 0 < measured && measured <= p.limit {
			return prefix, nil
		}
		if excess := measured - p.limit; 0 < excess && excess < count {
			p.window.renderingTokens = measured - count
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
			return "", fmt.Errorf("etl: decode token window: %w", err)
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
