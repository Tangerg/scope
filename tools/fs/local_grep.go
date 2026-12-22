package fs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/Tangerg/scope/tools/content"
	"github.com/Tangerg/scope/tools/internal/contextreader"
)

const (
	// Matching holds one whole file in memory, so its size is bounded.
	maximumGrepFileBytes = 32 << 20
	// grepOutputBudget caps the line bytes one search returns, so an oversized
	// line cannot fill the response.
	grepOutputBudget = 1 << 20
	// Files are searched a batch at a time. A batch bounds the work discarded
	// once a response is full.
	grepBatchFiles = 128
)

// grepSearch accumulates one bounded response. Files are matched concurrently
// and admitted in walk order, so the response never depends on scheduling.
type grepSearch struct {
	ctx           context.Context
	root          *os.Root
	expression    *regexp.Regexp
	glob          string
	mode          GrepOutputMode
	before, after int
	limit         int
	budget        int
	response      GrepResponse
}

func newGrepSearch(ctx context.Context, root *os.Root, in GrepRequest) (*grepSearch, error) {
	limit, err := in.resultLimit()
	if err != nil {
		return nil, err
	}
	mode, err := in.OutputMode.Normalize()
	if err != nil {
		return nil, err
	}
	expression, err := in.expression()
	if err != nil {
		return nil, err
	}
	return &grepSearch{
		ctx: ctx, root: root, expression: expression, glob: in.FileGlob, mode: mode,
		before: in.BeforeContextLines, after: in.AfterContextLines, limit: limit, budget: grepOutputBudget,
	}, nil
}

func (g *grepSearch) run(base string, directory bool) error {
	if directory {
		return g.directory(filepath.ToSlash(base))
	}
	path := filepath.ToSlash(base)
	admitted, err := g.selects(path)
	if err != nil || !admitted {
		return err
	}
	found := g.file(path)
	if found.err != nil {
		return found.err
	}
	g.admit(path, found)
	return nil
}

func (g *grepSearch) directory(base string) error {
	batch := make([]string, 0, grepBatchFiles)
	err := fs.WalkDir(globFilesystem{FS: g.root.FS(), ctx: g.ctx}, base, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := g.ctx.Err(); err != nil {
			return err
		}
		if path != base && strings.HasPrefix(entry.Name(), ".") {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		if admitted, err := g.selects(path); err != nil || !admitted {
			return err
		}
		batch = append(batch, path)
		if len(batch) < grepBatchFiles {
			return nil
		}
		err := g.files(batch)
		batch = batch[:0]
		if err == nil && g.response.Truncated {
			return fs.SkipAll
		}
		return err
	})
	if err != nil {
		return err
	}
	return g.files(batch)
}

func (g *grepSearch) files(paths []string) error {
	found := make([]fileMatches, len(paths))
	var claimed atomic.Int64
	var workers sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), len(paths)) {
		workers.Go(func() {
			for {
				index := int(claimed.Add(1)) - 1
				if index >= len(paths) {
					return
				}
				found[index] = g.file(paths[index])
			}
		})
	}
	workers.Wait()
	for index, path := range paths {
		if g.response.Truncated {
			return nil
		}
		switch err := found[index].err; {
		case err == nil:
			g.admit(path, found[index])
		case errors.Is(err, ErrBinaryFile):
		case errors.Is(err, ErrFileTooLarge):
			g.response.SkippedFiles = append(g.response.SkippedFiles, path)
		default:
			return err
		}
	}
	return nil
}

// A glob without a separator matches the file name; otherwise it matches the
// root-relative path.
func (g *grepSearch) selects(path string) (bool, error) {
	if g.glob == "" {
		return true, nil
	}
	if !strings.Contains(g.glob, "/") {
		path = path[strings.LastIndexByte(path, '/')+1:]
	}
	return doublestar.Match(g.glob, path)
}

type fileMatches struct {
	count int
	lines []matchedLine
	err   error
}

type matchedLine struct {
	number int
	text   string
	kind   GrepLineKind
}

func (g *grepSearch) file(path string) fileMatches {
	text, err := g.read(path)
	if err != nil {
		return fileMatches{err: err}
	}
	if g.mode == GrepOutputContent {
		lines := g.lines(text)
		return fileMatches{count: len(lines), lines: lines}
	}
	var found fileMatches
	for range g.matches(text) {
		found.count++
		if g.mode == GrepOutputFilesWithMatches {
			break
		}
	}
	return found
}

// Matching sees the text Read reports, so a pattern written against that text
// also finds it in files that use CRLF or a BOM.
func (g *grepSearch) read(path string) (_ string, err error) {
	file, info, err := openListedRootFile(g.ctx, g.root, filepath.FromSlash(path))
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	var data bytes.Buffer
	data.Grow(int(min(info.Size(), maximumGrepFileBytes)) + bytes.MinRead)
	if _, err = data.ReadFrom(io.LimitReader(contextreader.New(g.ctx, file), maximumGrepFileBytes+1)); err != nil {
		return "", err
	}
	if bytes.IndexByte(data.Bytes(), 0) >= 0 {
		return "", fmt.Errorf("%w: %s", ErrBinaryFile, path)
	}
	if data.Len() > maximumGrepFileBytes {
		return "", fmt.Errorf("%w: %s exceeds %d bytes", ErrFileTooLarge, path, maximumGrepFileBytes)
	}
	text, _, _ := normalizeText(data.Bytes())
	return text, nil
}

// matches yields the range of the lines each match covers, without the final
// line break. Several matches on one line yield it once.
func (g *grepSearch) matches(text string) iter.Seq2[int, int] {
	return func(yield func(int, int) bool) {
		for start := 0; start < len(text); {
			match := g.expression.FindStringIndex(text[start:])
			if match == nil {
				return
			}
			from, to := start+match[0], start+match[1]
			// A final line break ends the last line; no empty line follows it.
			if from == len(text) && text[from-1] == '\n' {
				return
			}
			if to > from {
				to--
			}
			from = strings.LastIndexByte(text[:from], '\n') + 1
			if end := strings.IndexByte(text[to:], '\n'); end >= 0 {
				to += end
			} else {
				to = len(text)
			}
			if !yield(from, to) {
				return
			}
			start = to + 1
		}
	}
}

// lines collects matches with their context and stops once it holds more than
// any response admits, which is what proves the response truncated.
func (g *grepSearch) lines(text string) []matchedLine {
	var found []matchedLine
	var source []string
	size, offset, line, reported := 0, 0, 0, 0
	report := func(number int, text string, kind GrepLineKind) {
		found = append(found, matchedLine{number: number + 1, text: text, kind: kind})
		size += len(text)
	}
	surround := func(from, to int) {
		for ; from < to; from++ {
			report(from, source[from], GrepLineContext)
			reported = from + 1
		}
	}
	for from, to := range g.matches(text) {
		line += strings.Count(text[offset:from], "\n")
		offset = from
		if source == nil {
			source = strings.Split(strings.TrimSuffix(text, "\n"), "\n")
		} else {
			surround(reported, min(reported+g.after, line))
		}
		surround(max(reported, line-g.before), line)
		report(line, text[from:to], GrepLineMatch)
		reported = line + 1 + strings.Count(text[from:to], "\n")
		if len(found) > g.limit || size > grepOutputBudget {
			return found
		}
	}
	if source != nil {
		surround(reported, min(reported+g.after, len(source)))
	}
	return found
}

func (g *grepSearch) admit(path string, found fileMatches) {
	if found.count == 0 {
		return
	}
	switch g.mode {
	case GrepOutputFilesWithMatches:
		if g.response.Truncated = len(g.response.Files) == g.limit; !g.response.Truncated {
			g.response.Files = append(g.response.Files, path)
		}
	case GrepOutputCount:
		if g.response.Truncated = len(g.response.Counts) == g.limit; !g.response.Truncated {
			g.response.Counts = append(g.response.Counts, GrepFileCount{Path: path, Count: found.count})
		}
	default:
		for _, line := range found.lines {
			if g.response.Truncated = len(g.response.Lines) == g.limit || len(line.text) > g.budget; g.response.Truncated {
				return
			}
			g.budget -= len(line.text)
			g.response.Lines = append(g.response.Lines, GrepLine{
				Path: path, Line: line.number, Content: content.New([]byte(line.text)), Kind: line.kind,
			})
		}
	}
}
