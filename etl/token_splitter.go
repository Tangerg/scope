package etl

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/tokenizer"
	"github.com/Tangerg/scope/etl/internal/tokenwindow"
)

const (
	defaultMaxTokensPerChunk = 800
	defaultMinTokensPerChunk = 350
	defaultMaxChunks         = 10_000
	sentenceTerminators      = ".?!\n。？！"
	DefaultMaxSearchWork     = 8 << 20
)

// ErrChunkLimitExceeded reports a text that needs more than MaxChunks chunks.
var ErrChunkLimitExceeded = errors.New("etl: chunk limit exceeded")

// ErrChunkBudgetTooSmall reports a text of which not even the first character
// fits into MaxTokensPerChunk.
var ErrChunkBudgetTooSmall = errors.New("etl: chunk token budget is too small")

// ErrSearchBudgetExceeded reports that the search for a chunk needs more than
// MaxSearchWork.
var ErrSearchBudgetExceeded = tokenwindow.ErrSearchBudgetExceeded

// TokenSplitterConfig configures a [TokenSplitter]. Zero limits select
// defaults.
type TokenSplitterConfig struct {
	Tokenizer tokenizer.Tokenizer

	MaxTokensPerChunk int
	MinTokensPerChunk int
	MaxChunks         int
	// MaxSearchWork limits the work to find one chunk, in bytes rendered or
	// encoded plus tokens decoded. Zero selects [DefaultMaxSearchWork].
	MaxSearchWork int
	// PreserveNewlines keeps newlines, each of which otherwise becomes a space.
	PreserveNewlines bool
}

// TokenSplitter is a [TextSplitter] that limits the tokens of each chunk. It
// ends a chunk after a sentence if the chunk then still has MinTokensPerChunk
// tokens.
type TokenSplitter struct {
	tokenizer         tokenizer.Tokenizer
	maxTokensPerChunk int
	minTokensPerChunk int
	maxChunks         int
	maxSearchWork     int
	preserveNewlines  bool
}

func NewTokenSplitter(config TokenSplitterConfig) (*TokenSplitter, error) {
	if lo.IsNil(config.Tokenizer) {
		return nil, errors.New("etl: tokenizer is required")
	}
	if config.MaxTokensPerChunk < 0 || config.MinTokensPerChunk < 0 || config.MaxChunks < 0 || config.MaxSearchWork < 0 {
		return nil, errors.New("etl: token splitter limits must not be negative")
	}
	if config.MaxTokensPerChunk == 0 {
		config.MaxTokensPerChunk = defaultMaxTokensPerChunk
	}
	if config.MinTokensPerChunk == 0 {
		config.MinTokensPerChunk = min(defaultMinTokensPerChunk, config.MaxTokensPerChunk)
	}
	if config.MaxSearchWork == 0 {
		config.MaxSearchWork = DefaultMaxSearchWork
	}
	if config.MaxChunks == 0 {
		config.MaxChunks = defaultMaxChunks
	}
	if config.MinTokensPerChunk > config.MaxTokensPerChunk {
		return nil, fmt.Errorf(
			"etl: minimum chunk tokens %d exceed maximum %d",
			config.MinTokensPerChunk,
			config.MaxTokensPerChunk,
		)
	}

	return &TokenSplitter{
		tokenizer:         config.Tokenizer,
		maxTokensPerChunk: config.MaxTokensPerChunk,
		minTokensPerChunk: config.MinTokensPerChunk,
		maxChunks:         config.MaxChunks,
		maxSearchWork:     config.MaxSearchWork,
		preserveNewlines:  config.PreserveNewlines,
	}, nil
}

// SplitText returns chunks without surrounding white space. Each has at most
// MaxTokensPerChunk tokens when it is encoded on its own.
func (t *TokenSplitter) SplitText(ctx context.Context, text string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateTextEncoding(text); err != nil {
		return nil, err
	}
	text = t.clean(text)
	if text == "" {
		return nil, nil
	}

	var chunks []string
	var window tokenwindow.Window
	for text != "" {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(chunks) == t.maxChunks {
			return nil, fmt.Errorf("%w: maximum is %d", ErrChunkLimitExceeded, t.maxChunks)
		}
		candidate, err := window.Prefix(ctx, t.tokenizer, text, t.maxTokensPerChunk, t.maxSearchWork, strings.TrimSpace)
		if err != nil {
			return nil, fmt.Errorf("etl: select token window: %w", err)
		}
		if candidate == "" {
			return nil, fmt.Errorf("%w: maximum is %d", ErrChunkBudgetTooSmall, t.maxTokensPerChunk)
		}
		selected, err := t.preferSentenceBoundary(ctx, candidate)
		if err != nil {
			return nil, err
		}
		text = strings.TrimSpace(text[len(selected):])
		chunks = append(chunks, strings.TrimSpace(selected))
	}
	return chunks, nil
}

func (t *TokenSplitter) preferSentenceBoundary(ctx context.Context, window string) (string, error) {
	terminator := strings.LastIndexAny(window, sentenceTerminators)
	if terminator < 0 {
		return window, nil
	}
	_, size := utf8.DecodeRuneInString(window[terminator:])
	boundary := terminator + size
	if boundary == len(window) {
		return window, nil
	}
	prefix := window[:boundary]
	tokens, err := t.tokenizer.Encode(ctx, strings.TrimSpace(prefix))
	if err != nil {
		return "", fmt.Errorf("etl: measure sentence boundary: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if len(tokens) < t.minTokensPerChunk || len(tokens) > t.maxTokensPerChunk {
		return window, nil
	}
	return prefix, nil
}

func (t *TokenSplitter) clean(text string) string {
	if !t.preserveNewlines {
		text = strings.ReplaceAll(text, "\n", " ")
	}
	return strings.TrimSpace(text)
}
