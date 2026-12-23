package markdown_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/etl"
	markdownsplitter "github.com/Tangerg/scope/etl/markdown"
)

type runeTokenizer struct{}

func (runeTokenizer) Encode(ctx context.Context, text string) ([]int, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	tokens := make([]int, 0, len(text))
	for _, value := range text {
		tokens = append(tokens, int(value))
	}
	return tokens, nil
}

func (runeTokenizer) Decode(ctx context.Context, tokens []int) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	values := make([]rune, len(tokens))
	for index, token := range tokens {
		values[index] = rune(token)
	}
	return string(values), nil
}

type countingTokenizer struct {
	runeTokenizer
	encoded *int
}

func (c countingTokenizer) Encode(ctx context.Context, text string) ([]int, error) {
	*c.encoded += len(text)
	return c.runeTokenizer.Encode(ctx, text)
}

func TestSplitterTokenizesTheSourceAFewTimes(t *testing.T) {
	const line = "one setting and its documented default"
	heading := "# Reference\n\n## " + strings.Repeat("Order routing ", 6) + "\n\n"
	for name, body := range map[string]string{
		"list":       strings.Repeat("- "+line+"\n", 2000),
		"table":      "| setting |\n|---|\n" + strings.Repeat("| "+line+" |\n", 2000),
		"code":       "```go\n" + strings.Repeat(line+"\n", 2000) + "```\n",
		"paragraphs": strings.Repeat(line+".\n\n", 2000),
		"prose":      strings.Repeat(line+". ", 2000),
	} {
		for _, limit := range []int{500, 5000, 20000} {
			var encoded int
			splitter, err := markdownsplitter.NewTextSplitter(markdownsplitter.TextSplitterConfig{
				Tokenizer: countingTokenizer{encoded: &encoded}, MaxTokensPerChunk: limit,
			})
			if err != nil {
				t.Fatal(err)
			}
			chunks, err := splitter.SplitText(t.Context(), heading+body)
			if err != nil {
				t.Fatal(err)
			}
			if len(chunks) < len(body)/limit || encoded > 12*len(body) {
				t.Errorf("%s in %d-token chunks: tokenized %.1f times the source for %d chunks", name, limit, float64(encoded)/float64(len(body)), len(chunks))
			}
		}
	}
}

func TestSplitterRepeatsHeadingPathAndTableHeader(t *testing.T) {
	const (
		heading = "# Catalog"
		header  = "| Name | Price |\n| --- | --- |"
		source  = heading + "\n\n" + header + "\n| Alpha | 1 |\n| Beta | 2 |\n| Gamma | 3 |"
	)
	limit := len([]rune(heading + "\n\n" + header + "\n| Alpha | 1 |"))
	splitter := newSplitter(t, limit, 0)

	chunks, err := splitter.SplitText(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 3 {
		t.Fatalf("chunk count = %d, want 3: %#v", len(chunks), chunks)
	}
	for index, chunk := range chunks {
		if !strings.HasPrefix(chunk, heading+"\n\n"+header) {
			t.Fatalf("chunk %d lacks heading path or table header: %q", index, chunk)
		}
		assertWithinLimit(t, chunk, limit)
	}
}

func TestSplitterKeepsListItemsWhole(t *testing.T) {
	const (
		heading = "# Tasks"
		first   = "- alpha item"
		second  = "- beta item"
		third   = "- gamma item"
		source  = heading + "\n\n" + first + "\n" + second + "\n" + third
	)
	limit := len([]rune(heading + "\n\n" + first))
	splitter := newSplitter(t, limit, 0)

	chunks, err := splitter.SplitText(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 3 {
		t.Fatalf("chunk count = %d, want 3: %#v", len(chunks), chunks)
	}
	for _, want := range []string{first, second, third} {
		matched := false
		for _, chunk := range chunks {
			if strings.Contains(chunk, want) {
				matched = true
			}
		}
		if !matched {
			t.Fatalf("list item %q was lost or severed: %#v", want, chunks)
		}
	}
}

func TestSplitterRepeatsFencesAroundCodeLines(t *testing.T) {
	const (
		heading = "# Example"
		opening = "```go"
		closing = "```"
		source  = heading + "\n\n" + opening + "\nfirst()\nsecond()\nthird()\n" + closing
	)
	limit := len([]rune(heading + "\n\n" + opening + "\nsecond()\n" + closing))
	splitter := newSplitter(t, limit, 0)

	chunks, err := splitter.SplitText(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 3 {
		t.Fatalf("chunk count = %d, want 3: %#v", len(chunks), chunks)
	}
	for index, chunk := range chunks {
		if strings.Count(chunk, opening) != 1 || !strings.HasSuffix(chunk, closing) {
			t.Fatalf("chunk %d has invalid code fences: %q", index, chunk)
		}
		assertWithinLimit(t, chunk, limit)
	}
}

func TestSplitterUsesParsedFencedCodeBoundaries(t *testing.T) {
	for _, separator := range []string{"\n  \n", "\n\t\n", "\r\n \t\r\n", "\n\n"} {
		for _, tail := range []string{"# Next\ntext", ""} {
			source := "```go\nfirst()\nsecond()\nthird()\n```" + separator + tail
			splitter := newSplitter(t, len("```go\nsecond()\n```"), 4)
			chunks, err := splitter.SplitText(t.Context(), source)
			want := []string{"```go\nfirst()\n```", "```go\nsecond()\n```", "```go\nthird()\n```"}
			if tail != "" {
				want = append(want, "# Next\n\ntext")
			}
			if err != nil || !slices.Equal(chunks, want) {
				t.Fatalf("separator=%q tail=%q chunks=%q error=%v", separator, tail, chunks, err)
			}
		}
	}
}

func TestSplitterUsesFullHeadingAncestry(t *testing.T) {
	const source = "# Guide\n\nintro\n\n## Install\n\nfirst paragraph\n\nsecond paragraph"
	limit := len([]rune("# Guide\n\n## Install\n\nsecond paragraph"))
	splitter := newSplitter(t, limit, 0)

	chunks, err := splitter.SplitText(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	last := chunks[len(chunks)-1]
	if !strings.HasPrefix(last, "# Guide\n\n## Install\n\n") {
		t.Fatalf("nested heading ancestry missing: %q", last)
	}
}

func TestSplitterPreservesTrailingHeadingWithoutBody(t *testing.T) {
	const (
		source    = "- first\n- second\n\n# Pending"
		maxTokens = 32
	)
	splitter := newSplitter(t, maxTokens, 0)

	chunks, err := splitter.SplitText(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 2 || chunks[1] != "# Pending" {
		t.Fatalf("chunks = %#v, want list and trailing heading", chunks)
	}
}

func TestSplitterPreservesConsecutivePeerHeadings(t *testing.T) {
	const (
		source    = "# First\n# Second"
		maxTokens = 16
	)
	splitter := newSplitter(t, maxTokens, 0)

	chunks, err := splitter.SplitText(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"# First", "# Second"}
	if !slices.Equal(chunks, want) {
		t.Fatalf("chunks = %#v, want %#v", chunks, want)
	}
}

func TestSplitterFallsBackToTokenWindowsForLongParagraph(t *testing.T) {
	const source = "abcdefghijklmnopqrstuvwxyz"
	splitter := newSplitter(t, 7, 0)

	chunks, err := splitter.SplitText(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 4 {
		t.Fatalf("chunk count = %d, want 4: %#v", len(chunks), chunks)
	}
	for _, chunk := range chunks {
		assertWithinLimit(t, chunk, 7)
	}
}

func TestSplitterEnforcesChunkLimit(t *testing.T) {
	splitter := newSplitter(t, 3, 2)
	_, err := splitter.SplitText(t.Context(), "abcdefghij")
	if !errors.Is(err, etl.ErrChunkLimitExceeded) {
		t.Fatalf("SplitText() error = %v, want ErrChunkLimitExceeded", err)
	}
}

func TestTransformPreservesLineage(t *testing.T) {
	splitterPolicy, err := markdownsplitter.NewTextSplitter(markdownsplitter.TextSplitterConfig{
		Tokenizer:         runeTokenizer{},
		MaxTokensPerChunk: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	splitter, err := etl.NewSplitter(etl.SplitterConfig{TextSplitter: splitterPolicy})
	if err != nil {
		t.Fatal(err)
	}
	doc, err := document.NewDocument("abcdefgh", nil)
	if err != nil {
		t.Fatal(err)
	}
	doc.ID = "source"
	if setErr := doc.Metadata.Set("tenant", "one"); setErr != nil {
		t.Fatal(setErr)
	}

	chunks, err := splitter.Split(t.Context(), []*document.Document{doc})
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 2 {
		t.Fatalf("chunk count = %d, want 2", len(chunks))
	}
	for _, chunk := range chunks {
		if chunk.Provenance == nil || len(chunk.Provenance.Chunks) == 0 || chunk.Provenance.Chunks[0].Parent != doc.ID {
			t.Fatalf("chunk parent: %+v", chunk.Provenance)
		}
	}
}

func TestSplitterValidatesConfigurationAndCancellation(t *testing.T) {
	var typedNil *nilTokenizer
	for _, config := range []markdownsplitter.TextSplitterConfig{
		{},
		{Tokenizer: typedNil},
		{Tokenizer: runeTokenizer{}, MaxTokensPerChunk: -1},
		{Tokenizer: runeTokenizer{}, MaxChunks: -1},
	} {
		if _, err := markdownsplitter.NewTextSplitter(config); err == nil {
			t.Fatalf("NewSplitter(%+v) error = nil", config)
		}
	}

	splitter := newSplitter(t, 10, 0)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := splitter.SplitText(ctx, "body"); !errors.Is(err, context.Canceled) {
		t.Fatalf("SplitText() error = %v, want context.Canceled", err)
	}
}

type nilTokenizer struct{}

func (*nilTokenizer) Encode(context.Context, string) ([]int, error) { return nil, nil }
func (*nilTokenizer) Decode(context.Context, []int) (string, error) { return "", nil }

func newSplitter(t *testing.T, maxTokens, maxChunks int) *markdownsplitter.TextSplitter {
	t.Helper()
	splitter, err := markdownsplitter.NewTextSplitter(markdownsplitter.TextSplitterConfig{
		Tokenizer:         runeTokenizer{},
		MaxTokensPerChunk: maxTokens,
		MaxChunks:         maxChunks,
	})
	if err != nil {
		t.Fatal(err)
	}
	return splitter
}

func assertWithinLimit(t *testing.T, chunk string, limit int) {
	t.Helper()
	if count := len([]rune(chunk)); count > limit {
		t.Fatalf("chunk has %d tokens, maximum is %d: %q", count, limit, chunk)
	}
}

func TestSplitterEmitsAHeadingAloneOnlyWhenNoSectionRepeatsIt(t *testing.T) {
	splitter := newSplitter(t, 1000, 0)
	chunks, err := splitter.SplitText(t.Context(), "# Empty\n\n# Guide\n\n## Setup\n\ntext\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"# Empty", "# Guide\n\n## Setup\n\ntext"}; !slices.Equal(chunks, want) {
		t.Fatalf("chunks = %q, want %q", chunks, want)
	}
}
