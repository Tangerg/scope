package fs

import (
	"context"
	"fmt"
	"regexp"
	"regexp/syntax"
	"slices"

	"github.com/Tangerg/scope/tools/internal/toolinput"

	"github.com/samber/lo"

	toolcontract "github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/jsonschema"
	"github.com/Tangerg/scope/tools/internal/toolfunc"
)

const grepToolName = "grep"

// GrepRequest patterns use the RE2 syntax of [regexp/syntax] and anchor to
// lines. Matches stay within a single line unless Multiline is set.
type GrepRequest struct {
	Pattern  string `json:"pattern" jsonschema_description:"Regular expression in RE2 syntax. ^ and $ anchor lines."`
	Path     string `json:"path,omitempty" jsonschema_description:"File or directory to search. Defaults to the workspace root."`
	FileGlob string `json:"file_glob,omitempty" jsonschema_description:"Optional file filter glob, such as **/*.go or *.{ts,tsx}."`

	IgnoreCase bool `json:"ignore_case,omitzero" jsonschema_description:"Case-insensitive search. Default false."`
	Multiline  bool `json:"multiline,omitzero" jsonschema_description:"Allow patterns to span line breaks. Default false."`

	BeforeContextLines int `json:"before_context_lines,omitzero" jsonschema_description:"Lines to include before each match. Defaults to 0."`
	AfterContextLines  int `json:"after_context_lines,omitzero" jsonschema_description:"Lines to include after each match. Defaults to 0."`

	OutputMode GrepOutputMode `json:"output_mode,omitempty" jsonschema_description:"Result projection: content (default), files_with_matches, or count."`

	MaxResults int `json:"max_results,omitzero" jsonschema_description:"Maximum result entries. Omit to use the executor default."`
}

func (g GrepRequest) Validate() error {
	return toolinput.Rejection(g.inputError())
}

func (g GrepRequest) inputError() error {
	if _, err := g.resultLimit(); err != nil {
		return err
	}
	if _, err := g.OutputMode.Normalize(); err != nil {
		return err
	}
	_, err := g.expression()
	return err
}

func (g GrepRequest) resultLimit() (int, error) {
	for _, lines := range []int{g.BeforeContextLines, g.AfterContextLines} {
		if lines < 0 || lines > maximumContextLines {
			return 0, invalidInputf("grep context lines must be between 0 and %d", maximumContextLines)
		}
	}
	limit, err := searchResultLimit(g.MaxResults, defaultGrepMaxResults)
	if err != nil {
		return 0, err
	}
	if len(g.Pattern) < minimumPatternLength {
		return 0, ErrEmptyPattern
	}
	if g.FileGlob != "" {
		if err := validateGlobPattern(g.FileGlob); err != nil {
			return 0, err
		}
	}
	return limit, nil
}

func (g GrepRequest) expression() (*regexp.Regexp, error) {
	flags := syntax.PerlX | syntax.UnicodeGroups
	if g.IgnoreCase {
		flags |= syntax.FoldCase
	}
	if g.Multiline {
		flags |= syntax.ClassNL | syntax.DotNL
	}
	tree, err := syntax.Parse(g.Pattern, flags)
	if err != nil {
		return nil, invalidInputf("invalid pattern: %v", err)
	}
	if err = g.anchorToLines(tree); err != nil {
		return nil, err
	}
	expression, err := regexp.Compile(tree.String())
	if err != nil {
		return nil, invalidInputf("invalid pattern: %v", err)
	}
	return expression, nil
}

// A search resumes at a line start, where a text anchor would match again, so
// every anchor belongs to a line. Without Multiline no node may consume a line
// break, which keeps each match inside one line however the pattern is written.
func (g GrepRequest) anchorToLines(node *syntax.Regexp) error {
	switch node.Op {
	case syntax.OpBeginText:
		node.Op = syntax.OpBeginLine
	case syntax.OpEndText:
		node.Op = syntax.OpEndLine
	case syntax.OpAnyChar:
		if !g.Multiline {
			node.Op = syntax.OpAnyCharNotNL
		}
	case syntax.OpCharClass:
		if !g.Multiline {
			node.Rune = withoutLineBreak(node.Rune)
		}
	case syntax.OpLiteral:
		if !g.Multiline && slices.Contains(node.Rune, '\n') {
			return invalidInputf("pattern contains a line break; set multiline to match across lines")
		}
	}
	for _, child := range node.Sub {
		if err := g.anchorToLines(child); err != nil {
			return err
		}
	}
	return nil
}

func withoutLineBreak(ranges []rune) []rune {
	kept := make([]rune, 0, len(ranges)+2)
	for bounds := range slices.Chunk(ranges, 2) {
		low, high := bounds[0], bounds[1]
		if low > '\n' || high < '\n' {
			kept = append(kept, low, high)
			continue
		}
		if low < '\n' {
			kept = append(kept, low, '\n'-1)
		}
		if high > '\n' {
			kept = append(kept, '\n'+1, high)
		}
	}
	return kept
}

// Exactly one of Lines, Files, or Counts is populated according to OutputMode.
type GrepResponse struct {
	Lines     []GrepLine      `json:"lines,omitempty"`
	Files     []string        `json:"files,omitempty"`
	Counts    []GrepFileCount `json:"counts,omitempty"`
	Truncated bool            `json:"truncated,omitzero"`
	// SkippedFiles names text files too large to search, whose matches are unknown.
	SkippedFiles []string `json:"skipped_files,omitempty"`
}

func NewGrepTool(executor Grepper) (toolcontract.Tool, error) {
	if lo.IsNil(executor) {
		return nil, ErrNilExecutor
	}
	typed, err := toolfunc.NewConcurrent(
		toolcontract.FuncConfig{
			Effect: toolcontract.EffectSafe,
			Name:   grepToolName,
			Description: fmt.Sprintf("Search file contents with a regular expression in RE2 syntax. Binary files never match. Use this instead of running grep or rg through shell. "+
				"Set output_mode=files_with_matches when only file paths are needed; use count for per-file match counts. "+
				"Set multiline=true only for patterns that span line breaks. Omit max_results to use the default limit of %d entries.", defaultGrepMaxResults),
		},
		func(ctx context.Context, req GrepRequest) (GrepResponse, error) {
			response, err := executor.Grep(ctx, req)
			if err != nil {
				return GrepResponse{}, lookupError("fs.grep", req.Path, err)
			}
			return response, nil
		},
	)
	if err != nil {
		return nil, fmt.Errorf("fs.NewGrepTool: %w", err)
	}
	return typed, nil
}

func (GrepRequest) JSONSchemaConstraints() jsonschema.Constraints {
	return jsonschema.Constraints{Properties: map[string]jsonschema.Constraints{
		"pattern":              {MinLength: new(uint64(minimumPatternLength))},
		"before_context_lines": {Minimum: new(float64(0)), Maximum: new(float64(maximumContextLines))},
		"after_context_lines":  {Minimum: new(float64(0)), Maximum: new(float64(maximumContextLines))},
		"max_results":          {Minimum: new(float64(1)), Maximum: new(float64(maximumSearchResults))},
	}}
}
