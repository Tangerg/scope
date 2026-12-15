// Package textread provides bounded UTF-8 line scanning for filesystem
// adapters with different consumer result policies.
package textread

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/tools/internal/contextreader"
)

const (
	scanBufferBytes       = 64 << 10
	inputLimitProbeBytes  = 1
	maxLineDelimiterBytes = len("\r\n")
)

var utf8ByteOrderMark = [...]byte{0xef, 0xbb, 0xbf}

var (
	ErrInvalidLimits = errors.New("textread: invalid scan limits")
	ErrInputTooLarge = errors.New("textread: input exceeds its byte limit")
	ErrLineTooLarge  = errors.New("textread: line exceeds its byte limit")
)

type lineError struct {
	number int
	cause  error
}

func (l *lineError) Error() string { return l.cause.Error() }
func (l *lineError) Unwrap() error { return l.cause }

// LineNumber returns the one-based line attached to a scan failure, or zero
// when the failure is not line-specific.
func LineNumber(err error) int {
	if target, ok := errors.AsType[*lineError](err); ok {
		return target.number
	}
	return 0
}

// Options defines one complete scan. Offset is the number of leading lines to
// skip, MaxLines zero means the rest of the file, and PartialLine permits the last selected line
// to be clipped at a UTF-8 boundary when the output budget is exhausted.
type Options struct {
	InputBytes  int64
	LineBytes   int
	OutputBytes int
	Offset      int
	MaxLines    int
	PartialLine bool
}

// Limits define one complete UTF-8 line scan without prescribing what a
// consumer retains. InputBytes includes line separators and a UTF-8 BOM;
// LineBytes applies after BOM/CRLF normalization.
type Limits struct {
	InputBytes int64
	LineBytes  int
}

// Result reports normalized LF text and the whole-file line count. Offset is
// the number of lines before Content, at most TotalLines, and Lines the number
// of lines Content holds; counts carry no numbering base. OutputTruncated
// reports that the output byte budget clipped the selected window.
type Result struct {
	Content         string
	Offset          int
	Lines           int
	TotalLines      int
	OutputTruncated bool
}

// Truncated reports whether Content omits any line or byte of the file.
func (r Result) Truncated() bool {
	return r.Offset > 0 || r.Offset+r.Lines < r.TotalLines || r.OutputTruncated
}

// Scan validates and counts the complete admitted input while retaining only
// the selected output window.
func Scan(ctx context.Context, source io.Reader, options Options) (Result, error) {
	if options.OutputBytes <= 0 || options.Offset < 0 || options.MaxLines < 0 {
		return Result{}, ErrInvalidLimits
	}
	collector := lineCollector{
		start:       options.Offset,
		maxLines:    options.MaxLines,
		maxBytes:    options.OutputBytes,
		partialLine: options.PartialLine,
	}
	err := VisitLines(ctx, source, Limits{InputBytes: options.InputBytes, LineBytes: options.LineBytes},
		func(_ int, line []byte) error {
			collector.consume(line)
			return nil
		})
	if err != nil {
		return Result{}, err
	}
	return collector.result(), nil
}

// VisitLines validates and normalizes each line before calling visit with its
// one-based number. Visits are incremental: a later input or callback error
// does not undo earlier visits. The line slice is valid only until visit
// returns. If the source returned a non-EOF error with buffered data, the
// returned error includes a [SourceError] even when a visitor or validation
// stopped the scan first. A trailing newline contributes a final empty line,
// matching Scan's editor-facing line identity.
func VisitLines(ctx context.Context, source io.Reader, limits Limits, visit func(number int, line []byte) error) (err error) {
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	if lo.IsNil(source) || limits.InputBytes <= 0 || limits.InputBytes == math.MaxInt64 ||
		limits.LineBytes <= 0 || limits.LineBytes > math.MaxInt-len(utf8ByteOrderMark)-maxLineDelimiterBytes ||
		visit == nil {
		return ErrInvalidLimits
	}

	input := &scanInput{reader: io.LimitReader(source, limits.InputBytes+inputLimitProbeBytes)}
	defer func() {
		if input.failure != nil && !errors.Is(err, input.failure) {
			err = errors.Join(err, input.failure)
		}
	}()
	reader := bufio.NewReaderSize(contextreader.New(ctx, input), scanBufferBytes)
	scanner := lineScanner{limits: limits, visit: visit, line: make([]byte, 0, scanBufferBytes)}
	for {
		if err := context.Cause(ctx); err != nil {
			return err
		}
		fragment, readErr := reader.ReadSlice('\n')
		if err := context.Cause(ctx); err != nil {
			return err
		}
		if err := scanner.append(fragment); err != nil {
			return err
		}
		done, err := scanner.accept(ctx, readErr, input.bytes)
		if err != nil || done {
			return err
		}
	}
}

type lineScanner struct {
	limits           Limits
	visit            func(number int, line []byte) error
	line             []byte
	lineNumber       int
	endedWithNewline bool
}

func (l *lineScanner) append(fragment []byte) error {
	rawLimit := l.limits.LineBytes + maxLineDelimiterBytes
	if l.lineNumber == 0 {
		rawLimit += len(utf8ByteOrderMark)
	}
	if len(fragment) > rawLimit-len(l.line) {
		return &lineError{number: l.lineNumber + 1, cause: ErrLineTooLarge}
	}
	l.line = append(l.line, fragment...)
	return nil
}

func (l *lineScanner) accept(ctx context.Context, readErr error, inputBytes int64) (bool, error) {
	//nolint:errorlint // Only bare sentinels are control signals; compound errors preserve read failures.
	switch readErr {
	case nil:
		line := l.line[:len(l.line)-1]
		if len(line) > 0 && line[len(line)-1] == '\r' {
			line = line[:len(line)-1]
		}
		if err := l.consume(line); err != nil {
			return false, err
		}
		l.line = l.line[:0]
		l.endedWithNewline = true
		return false, nil
	case bufio.ErrBufferFull:
		l.endedWithNewline = false
		return false, nil
	case io.EOF:
		return true, l.finish(ctx, inputBytes)
	default:
		return false, readErr
	}
}

func (l *lineScanner) finish(ctx context.Context, inputBytes int64) error {
	if inputBytes > l.limits.InputBytes {
		return ErrInputTooLarge
	}
	if len(l.line) > 0 {
		if err := l.consume(l.line); err != nil {
			return err
		}
	} else if l.lineNumber == 0 || l.endedWithNewline {
		if err := l.consume(nil); err != nil {
			return err
		}
	}
	return context.Cause(ctx)
}

func (l *lineScanner) consume(raw []byte) error {
	line := normalizeLine(raw, l.lineNumber == 0)
	l.lineNumber++
	if len(line) > l.limits.LineBytes {
		return &lineError{number: l.lineNumber, cause: ErrLineTooLarge}
	}
	if err := Validate(line); err != nil {
		return err
	}
	return l.visit(l.lineNumber, line)
}

type lineCollector struct {
	content     strings.Builder
	start       int
	maxLines    int
	maxBytes    int
	partialLine bool
	total       int
	selected    int
	clipped     bool
}

func (l *lineCollector) consume(line []byte) {
	index := l.total
	l.total++
	if index < l.start || l.clipped ||
		(l.maxLines > 0 && l.selected >= l.maxLines) {
		return
	}
	if l.append(line) {
		l.selected++
	}
}

func (l *lineCollector) append(line []byte) bool {
	separator := l.selected > 0
	remaining := l.maxBytes - l.content.Len()
	if separator {
		remaining--
	}
	if remaining < 0 {
		l.clipped = true
		return false
	}
	if len(line) <= remaining {
		if separator {
			l.content.WriteByte('\n')
		}
		l.content.Write(line)
		return true
	}
	if !l.partialLine {
		l.clipped = true
		return false
	}
	prefix := validPrefix(line, remaining)
	if prefix == 0 {
		l.clipped = true
		return false
	}
	if separator {
		l.content.WriteByte('\n')
	}
	l.content.Write(line[:prefix])
	l.clipped = true
	return true
}

func (l *lineCollector) result() Result {
	return Result{
		Content: l.content.String(), Offset: min(l.start, l.total), Lines: l.selected, TotalLines: l.total,
		OutputTruncated: l.clipped,
	}
}

func normalizeLine(line []byte, first bool) []byte {
	if first && bytes.HasPrefix(line, utf8ByteOrderMark[:]) {
		line = line[len(utf8ByteOrderMark):]
	}
	return line
}

func validPrefix(line []byte, limit int) int {
	prefix := min(len(line), max(limit, 0))
	for prefix > 0 && !utf8.Valid(line[:prefix]) {
		prefix--
	}
	return prefix
}

// SourceError identifies an observed read failure independently of content
// and visitor errors. Unwrap returns the original failure.
type SourceError struct{ cause error }

func (s *SourceError) Error() string { return "textread: read source: " + s.cause.Error() }
func (s *SourceError) Unwrap() error { return s.cause }

type scanInput struct {
	reader  io.Reader
	bytes   int64
	failure *SourceError
}

func (s *scanInput) Read(buffer []byte) (int, error) {
	read, err := s.reader.Read(buffer)
	s.bytes += int64(read)
	//nolint:errorlint // Only a bare EOF signals clean completion.
	if err != nil && err != io.EOF {
		s.failure = &SourceError{cause: err}
		return read, s.failure
	}
	return read, err
}
