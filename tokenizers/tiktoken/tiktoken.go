package tiktoken

import (
	"context"
	"errors"
	"fmt"
	"strings"

	tiktokenlib "github.com/tiktoken-go/tokenizer"

	"github.com/Tangerg/scope/core/tokenizer"
)

var (
	ErrInvalidEncoding = errors.New("tiktoken: invalid encoding")
	ErrUninitialized   = errors.New("tiktoken: tokenizer is not initialized")
)

// Encoding names a vocabulary. A count is right only with the vocabulary of the
// model.
type Encoding string

const (
	O200KBase  = Encoding(tiktokenlib.O200kBase)
	CL100KBase = Encoding(tiktokenlib.Cl100kBase)
	P50KBase   = Encoding(tiktokenlib.P50kBase)
	P50KEdit   = Encoding(tiktokenlib.P50kEdit)
	R50KBase   = Encoding(tiktokenlib.R50kBase)
)

func (e Encoding) Validate() error {
	switch e {
	case O200KBase, CL100KBase, P50KBase, P50KEdit, R50KBase:
		return nil
	default:
		return fmt.Errorf("%w: %q", ErrInvalidEncoding, e)
	}
}

const (
	reservedEndOfText   = "<|endoftext|>"
	reservedEndOfPrompt = "<|endofprompt|>"
	reservedFIMPrefix   = "<|fim_prefix|>"
	reservedFIMMiddle   = "<|fim_middle|>"
	reservedFIMSuffix   = "<|fim_suffix|>"
)

// The library does not decode the reserved tokens of a vocabulary.
func (e Encoding) reservedTokens() map[int]string {
	switch e {
	case O200KBase:
		return map[int]string{199999: reservedEndOfText, 200018: reservedEndOfPrompt}
	case CL100KBase:
		return map[int]string{100257: reservedEndOfText, 100258: reservedFIMPrefix, 100259: reservedFIMMiddle, 100260: reservedFIMSuffix, 100276: reservedEndOfPrompt}
	case P50KEdit:
		return map[int]string{50256: reservedEndOfText, 50281: reservedFIMPrefix, 50282: reservedFIMMiddle, 50283: reservedFIMSuffix}
	default:
		return map[int]string{50256: reservedEndOfText}
	}
}

var (
	_ tokenizer.TextCounter = Tokenizer{}
	_ tokenizer.Tokenizer   = Tokenizer{}
)

type codec interface {
	Count(string) (int, error)
	Encode(string) ([]uint, []string, error)
	Decode([]uint) (string, error)
}

// Tokenizer treats a marker such as <|endoftext|> in a text as ordinary text.
// Decode returns the marker for its reserved ID. It is safe for concurrent use.
type Tokenizer struct {
	encoding codec
	reserved map[int]string
}

func New(ctx context.Context, encoding Encoding) (Tokenizer, error) {
	if err := ctx.Err(); err != nil {
		return Tokenizer{}, err
	}
	if err := encoding.Validate(); err != nil {
		return Tokenizer{}, err
	}
	native, err := tiktokenlib.Get(tiktokenlib.Encoding(encoding))
	if err != nil {
		return Tokenizer{}, fmt.Errorf("tiktoken: initialize %q: %w", encoding, err)
	}
	native.SetErrorMode(tiktokenlib.ErrorModeNone)
	if err := ctx.Err(); err != nil {
		return Tokenizer{}, err
	}
	return Tokenizer{encoding: native, reserved: encoding.reservedTokens()}, nil
}

func (t Tokenizer) CountText(ctx context.Context, text string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := t.validate(); err != nil {
		return 0, err
	}
	count, err := t.encoding.Count(text)
	if err != nil {
		return 0, fmt.Errorf("tiktoken: count: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return count, nil
}

func (t Tokenizer) Encode(ctx context.Context, text string) ([]int, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := t.validate(); err != nil {
		return nil, err
	}
	native, _, err := t.encoding.Encode(text)
	if err != nil {
		return nil, fmt.Errorf("tiktoken: encode: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	tokens := make([]int, len(native))
	for index, token := range native {
		tokens[index] = int(token)
	}
	return tokens, nil
}

func (t Tokenizer) Decode(ctx context.Context, tokens []int) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := t.validate(); err != nil {
		return "", err
	}
	var text strings.Builder
	for index, token := range tokens {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		decoded, reserved := t.reserved[token]
		if !reserved {
			if token < 0 {
				return "", fmt.Errorf("tiktoken: decode token[%d]: ID %d is outside the vocabulary", index, token)
			}
			var err error
			decoded, err = t.encoding.Decode([]uint{uint(token)})
			if err != nil {
				return "", fmt.Errorf("tiktoken: decode token[%d]: %w", index, err)
			}
		}
		text.WriteString(decoded)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return text.String(), nil
}

func (t Tokenizer) validate() error {
	if t.encoding == nil {
		return ErrUninitialized
	}
	return nil
}
