package markdown

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/samber/lo"
	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/extension"
	extensionast "github.com/yuin/goldmark/v2/extension/ast"
	"github.com/yuin/goldmark/v2/parser"

	"github.com/Tangerg/scope/core/tokenizer"
	"github.com/Tangerg/scope/etl"
	"github.com/Tangerg/scope/etl/internal/tokenwindow"
)

const (
	defaultMaxTokensPerChunk = 800
	defaultMaxChunks         = 10_000
	minimumTableLines        = 3
	minimumCodeFenceLength   = 3
)

// ErrSemanticUnitTooLarge reports a Markdown unit that cannot be split without
// losing its semantic boundary.
var ErrSemanticUnitTooLarge = errors.New("markdown splitter: semantic unit exceeds token limit")

// TextSplitterConfig configures structure-aware Markdown chunking. Zero limits use
// documented defaults; negative limits are rejected.
type TextSplitterConfig struct {
	Tokenizer tokenizer.Tokenizer

	MaxTokensPerChunk int
	MaxChunks         int
	// MaxSearchWork bounds each paragraph prefix search in bytes rendered or
	// encoded plus tokens decoded; zero uses etl.DefaultMaxSearchWork.
	MaxSearchWork int
	// MaxExpandedBytes bounds source bytes before parsing and after reference expansion.
	// Zero uses DefaultMaxExpandedBytes.
	MaxExpandedBytes int
}

// TextSplitter is the etl.TextSplitter that produces token-bounded Markdown chunks without severing tables,
// list items, or code lines. Active heading ancestry is repeated in each chunk
// so independently retrieved chunks retain their section context.
type TextSplitter struct {
	references        referenceResolver
	tokenizer         tokenizer.Tokenizer
	maxTokensPerChunk int
	maxChunks         int
	maxSearchWork     int
}

func NewTextSplitter(config TextSplitterConfig) (*TextSplitter, error) {
	if lo.IsNil(config.Tokenizer) {
		return nil, errors.New("markdown splitter: tokenizer is required")
	}
	if config.MaxTokensPerChunk < 0 || config.MaxChunks < 0 || config.MaxSearchWork < 0 {
		return nil, errors.New("markdown splitter: limits must not be negative")
	}
	if config.MaxTokensPerChunk == 0 {
		config.MaxTokensPerChunk = defaultMaxTokensPerChunk
	}
	if config.MaxSearchWork == 0 {
		config.MaxSearchWork = etl.DefaultMaxSearchWork
	}
	if config.MaxChunks == 0 {
		config.MaxChunks = defaultMaxChunks
	}
	references, err := newReferenceResolver(parser.New(parser.WithExtensions(extension.NewTableParser())), config.MaxExpandedBytes)
	if err != nil {
		return nil, err
	}

	return &TextSplitter{
		references:        references,
		tokenizer:         config.Tokenizer,
		maxTokensPerChunk: config.MaxTokensPerChunk,
		maxChunks:         config.MaxChunks,
		maxSearchWork:     config.MaxSearchWork,
	}, nil
}

// SplitText splits one Markdown source string. Every returned chunk is
// non-empty and within MaxTokensPerChunk. The total is bounded by MaxChunks.
func (t *TextSplitter) SplitText(ctx context.Context, source string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := t.references.checkSize(len(source)); err != nil {
		return nil, err
	}
	if !utf8.ValidString(source) {
		return nil, fmt.Errorf("markdown splitter: %w: source is not valid UTF-8", etl.ErrInvalidTextEncoding)
	}
	if strings.TrimSpace(source) == "" {
		return nil, nil
	}

	sections, err := t.parseSections(ctx, []byte(source))
	if err != nil {
		return nil, err
	}
	chunks := make([]string, 0, min(len(sections), t.maxChunks))
	for _, section := range sections {
		sectionChunks, err := t.splitSection(ctx, section)
		if err != nil {
			return nil, err
		}
		if len(chunks)+len(sectionChunks) > t.maxChunks {
			return nil, fmt.Errorf("%w: maximum is %d", etl.ErrChunkLimitExceeded, t.maxChunks)
		}
		chunks = append(chunks, sectionChunks...)
	}
	return chunks, nil
}

type blockKind uint8

const (
	blockParagraph blockKind = iota
	blockTable
	blockList
	blockFencedCode
	blockIndentedCode
	blockAtomic
)

func (b blockKind) String() string {
	switch b {
	case blockParagraph:
		return "paragraph"
	case blockTable:
		return "table row"
	case blockList:
		return "list item"
	case blockFencedCode, blockIndentedCode:
		return "code line"
	default:
		return "block"
	}
}

type markdownBlock struct {
	kind    blockKind
	text    string
	parts   []string
	opening string
}

type markdownSection struct {
	headings []string
	blocks   []markdownBlock
}

type sectionBuilder struct {
	sections []markdownSection
	active   markdownSection
	path     headingPath
}

// openHeading emits a heading-only section only when the new heading closes
// it; a deeper heading repeats the active path, so emitting it would duplicate.
func (s *sectionBuilder) openHeading(level int, title string) {
	if len(s.active.blocks) > 0 || s.path.closes(level) {
		s.sections = append(s.sections, s.active)
	}
	s.path.push(level, title)
	s.active = markdownSection{headings: s.path.titles()}
}

func (s *sectionBuilder) addBlock(block markdownBlock) {
	s.active.blocks = append(s.active.blocks, block)
}

func (s *sectionBuilder) finish() []markdownSection {
	if len(s.active.blocks) > 0 || len(s.active.headings) > 0 {
		s.sections = append(s.sections, s.active)
	}
	return s.sections
}

func (t *TextSplitter) parseSections(ctx context.Context, source []byte) ([]markdownSection, error) {
	source, root, err := t.references.resolve(ctx, source)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var builder sectionBuilder
	for node := root.FirstChild(); node != nil; node = node.NextSibling() {
		if _, definition := node.(*ast.LinkReferenceDefinition); definition {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		start, end := nodeBounds(node, source)
		if start < 0 || end <= start {
			continue
		}
		raw := strings.Trim(string(source[start:end]), "\r\n")
		if strings.TrimSpace(raw) == "" {
			continue
		}
		if heading, ok := node.(*ast.Heading); ok {
			builder.openHeading(heading.Level, raw)
			continue
		}
		builder.addBlock(classifyBlock(source, node, end, raw))
	}
	return builder.finish(), nil
}

func nodeBounds(node ast.Node, source []byte) (int, int) {
	start := node.Pos()
	if start >= 0 {
		// Goldmark positions may begin after indentation, which is part of a
		// Markdown block's syntax even when it is absent from its AST content.
		start = bytes.LastIndexByte(source[:start], '\n') + 1
	}
	end := len(source)
	if next := node.NextSibling(); next != nil && next.Pos() >= 0 {
		end = bytes.LastIndexByte(source[:next.Pos()], '\n') + 1
	}
	return start, end
}

func classifyBlock(source []byte, node ast.Node, end int, raw string) markdownBlock {
	block := markdownBlock{text: raw}
	switch typed := node.(type) {
	case *ast.Paragraph:
		block.kind = blockParagraph
	case *extensionast.Table:
		block.kind = blockTable
	case *ast.List:
		block.kind = blockList
		block.parts = childSources(source, typed, end)
	case *ast.CodeBlock:
		block.kind = blockIndentedCode
		if typed.CodeBlockKind == ast.CodeBlockKindFenced {
			block.kind = blockFencedCode
			opening, _, _ := strings.Cut(raw, "\n")
			block.opening = strings.TrimSpace(opening)
			for line := range strings.Lines(typed.Value.Str(source)) {
				block.parts = append(block.parts, strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r"))
			}
		}
	default:
		block.kind = blockAtomic
	}
	return block
}

func childSources(source []byte, parent ast.Node, parentEnd int) []string {
	parts := make([]string, 0, parent.ChildCount())
	for child := parent.FirstChild(); child != nil; child = child.NextSibling() {
		start := child.Pos()
		end := parentEnd
		if next := child.NextSibling(); next != nil && next.Pos() >= 0 {
			end = next.Pos()
		}
		if start < 0 || end <= start {
			continue
		}
		if value := strings.TrimSpace(string(source[start:end])); value != "" {
			parts = append(parts, value)
		}
	}
	return parts
}

func (t *TextSplitter) splitSection(ctx context.Context, section markdownSection) ([]string, error) {
	prefix := strings.Join(section.headings, "\n\n")
	if len(section.blocks) == 0 {
		count, err := t.tokenCount(ctx, prefix)
		if err != nil {
			return nil, err
		}
		if count > t.maxTokensPerChunk {
			return nil, t.semanticUnitError(blockAtomic, count)
		}
		return []string{prefix}, nil
	}

	var parts []string
	for _, block := range section.blocks {
		blockParts, err := t.splitBlock(ctx, prefix, block)
		if err != nil {
			return nil, err
		}
		parts = append(parts, blockParts...)
	}
	chunks, err := t.groupSemanticUnits(ctx, prefix, blockAtomic, parts, func(parts []string) string {
		return strings.Join(parts, "\n\n")
	})
	if err != nil {
		return nil, err
	}
	for index, chunk := range chunks {
		chunks[index] = renderChunk(prefix, chunk)
	}
	return chunks, nil
}

func (t *TextSplitter) splitBlock(ctx context.Context, prefix string, block markdownBlock) ([]string, error) {
	count, err := t.tokenCount(ctx, renderChunk(prefix, block.text))
	if err != nil {
		return nil, err
	}
	if count <= t.maxTokensPerChunk {
		return []string{block.text}, nil
	}

	var units []string
	var render func([]string) string
	switch block.kind {
	case blockParagraph:
		return t.splitParagraph(ctx, prefix, block.text)
	case blockTable:
		lines := nonEmptyLines(block.text)
		if len(lines) >= minimumTableLines {
			header := strings.Join(lines[:2], "\n") + "\n"
			units = lines[2:]
			render = func(rows []string) string { return header + strings.Join(rows, "\n") }
		}
	case blockList:
		units = block.parts
		render = func(items []string) string { return strings.Join(items, "\n\n") }
	case blockFencedCode:
		units = block.parts
		render = func(lines []string) string {
			return block.opening + "\n" + strings.Join(lines, "\n") + "\n" + closingFence(block.opening)
		}
	case blockIndentedCode:
		units = strings.Split(block.text, "\n")
		render = func(lines []string) string { return strings.Join(lines, "\n") }
	}
	if len(units) == 0 {
		return nil, t.semanticUnitError(block.kind, count)
	}
	return t.groupSemanticUnits(ctx, prefix, block.kind, units, render)
}

func (t *TextSplitter) splitParagraph(ctx context.Context, prefix, paragraph string) ([]string, error) {
	paragraph = strings.TrimSpace(paragraph)
	protected := t.references.inlineRanges(paragraph)
	offset := 0
	render := func(body string) string {
		boundary := offset + len(body)
		for _, span := range protected {
			if span.containsBoundary(boundary) {
				return ""
			}
		}
		return renderChunk(prefix, strings.TrimSpace(body))
	}
	var chunks []string
	var window tokenwindow.Window
	for paragraph != "" {
		if len(chunks) == t.maxChunks {
			return nil, fmt.Errorf("%w: maximum is %d", etl.ErrChunkLimitExceeded, t.maxChunks)
		}
		selected, err := window.Prefix(ctx, t.tokenizer, paragraph, t.maxTokensPerChunk, t.maxSearchWork, render)
		if err != nil {
			return nil, fmt.Errorf("markdown splitter: select paragraph token window: %w", err)
		}
		if selected == "" {
			_, size := utf8.DecodeRuneInString(paragraph)
			for _, span := range protected {
				if span.containsBoundary(offset + size) {
					size = span.end - offset
				}
			}
			count, err := t.tokenCount(ctx, renderChunk(prefix, paragraph[:size]))
			if err != nil {
				return nil, err
			}
			return nil, t.semanticUnitError(blockParagraph, count)
		}
		rest := paragraph[len(selected):]
		paragraph = strings.TrimSpace(rest)
		offset += len(selected) + len(rest) - len(strings.TrimLeftFunc(rest, unicode.IsSpace))
		chunks = append(chunks, strings.TrimSpace(selected))
	}
	return chunks, nil
}

// groupSemanticUnits packs consecutive units into groups that fit the token
// limit with prefix. Each group is measured whole, because joining units can
// change their token counts. The search starts at the size of the previous
// group: growing one unit at a time would tokenize a group once per unit.
func (t *TextSplitter) groupSemanticUnits(
	ctx context.Context,
	prefix string,
	kind blockKind,
	units []string,
	render func([]string) string,
) ([]string, error) {
	var groups []string
	size := 1
	for len(units) > 0 {
		if len(groups) == t.maxChunks {
			return nil, fmt.Errorf("%w: maximum is %d", etl.ErrChunkLimitExceeded, t.maxChunks)
		}
		var group string
		var count int
		// fits units are known to fit and exceeds are known not to.
		fits, exceeds := 0, len(units)+1
		for probe, step := min(size, len(units)), 1; exceeds-fits > 1; step *= 2 {
			candidate := render(units[:probe])
			var err error
			if count, err = t.tokenCount(ctx, renderChunk(prefix, candidate)); err != nil {
				return nil, err
			}
			if count <= t.maxTokensPerChunk {
				fits, group = probe, candidate
			} else {
				exceeds = probe
			}
			switch {
			case exceeds > len(units):
				probe = min(fits+step, len(units))
			case fits == 0:
				probe = max(exceeds-step, 1)
			default:
				probe = fits + (exceeds-fits)/2
			}
		}
		if fits == 0 {
			return nil, t.semanticUnitError(kind, count)
		}
		groups = append(groups, group)
		units, size = units[fits:], fits
	}
	return groups, nil
}

func (t *TextSplitter) semanticUnitError(kind blockKind, count int) error {
	return fmt.Errorf(
		"%w: %s requires %d tokens; maximum is %d",
		ErrSemanticUnitTooLarge,
		kind,
		count,
		t.maxTokensPerChunk,
	)
}

func (t *TextSplitter) tokenCount(ctx context.Context, value string) (int, error) {
	tokens, err := t.tokenizer.Encode(ctx, value)
	if err != nil {
		return 0, fmt.Errorf("markdown splitter: measure chunk: %w", err)
	}
	return len(tokens), ctx.Err()
}

func renderChunk(prefix, body string) string {
	prefix = strings.TrimSpace(prefix)
	body = strings.Trim(body, "\r\n")
	switch {
	case prefix == "":
		return body
	case body == "":
		return prefix
	default:
		return prefix + "\n\n" + body
	}
}

func nonEmptyLines(value string) []string {
	lines := strings.Split(value, "\n")
	kept := lines[:0]
	for _, line := range lines {
		if strings.TrimSpace(line) != "" {
			kept = append(kept, line)
		}
	}
	return kept
}

func closingFence(opening string) string {
	trimmed := strings.TrimLeft(opening, " \t")
	indent := opening[:len(opening)-len(trimmed)]
	if trimmed == "" || (trimmed[0] != '`' && trimmed[0] != '~') {
		return "```"
	}
	return indent + strings.Repeat(string(trimmed[0]), max(minimumCodeFenceLength, fenceRun(trimmed)))
}

// fenceRun counts the repeated fence character that begins a nonempty line.
func fenceRun(line string) int {
	count := 0
	for count < len(line) && line[count] == line[0] {
		count++
	}
	return count
}
