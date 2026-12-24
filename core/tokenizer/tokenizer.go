package tokenizer

import "context"

// TextCounter counts the tokens of a text, with a local vocabulary or by asking
// a provider.
type TextCounter interface {
	// CountText returns a count that is not negative. Its error keeps the
	// identity of a canceled or expired context, and
	// [github.com/Tangerg/scope/core/invocation.ClassifyFailure] states what it
	// proves about a call of the provider.
	CountText(ctx context.Context, text string) (int, error)
}

type Encoder interface {
	// Encode returns the token IDs of text. The caller owns the slice.
	Encode(ctx context.Context, text string) ([]int, error)
}

type Decoder interface {
	// Decode does not keep tokens. An ID outside the vocabulary is an error.
	Decode(ctx context.Context, tokens []int) (string, error)
}

type Tokenizer interface {
	Encoder
	Decoder
}
