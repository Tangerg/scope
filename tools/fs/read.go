package fs

import (
	"context"
	"fmt"

	"github.com/samber/lo"

	toolcontract "github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/tools/internal/toolfunc"
)

const readToolName = "read"

// StartLine is one-based to match editors, grep, and language servers.
type ReadRequest struct {
	Path      string `json:"path" jsonschema:"minLength=1" jsonschema_description:"File path, absolute or relative to the workspace root."`
	StartLine int    `json:"start_line,omitzero" jsonschema:"minimum=1" jsonschema_description:"1-based line at which to start. Omit to start at line 1."`
	MaxLines  int    `json:"max_lines,omitzero" jsonschema:"minimum=1" jsonschema_description:"Maximum lines to return. Omit to read through the end of the file."`
}

// StartLine and EndLine are one-based and inclusive.
type ReadResponse struct {
	Content    string `json:"content"`
	StartLine  int    `json:"start_line"`
	EndLine    int    `json:"end_line"`
	TotalLines int    `json:"total_lines"`
	Truncated  bool   `json:"truncated,omitzero"`
}

func NewReadTool(executor Reader) (toolcontract.Tool, error) {
	if lo.IsNil(executor) {
		return nil, ErrNilExecutor
	}
	typed, err := toolfunc.NewConcurrent(
		toolcontract.FuncConfig{
			Effect: toolcontract.EffectSafe,
			Name:   readToolName,
			Description: "Read a text file from the filesystem. Returns the requested line range with the total line count and a truncation flag. " +
				"By default returns the admitted file up to the backend's input, line, and output bounds; pass start_line and max_lines to page by 1-based line number. " +
				"Call this in parallel when you need several files at once. " +
				"Binary files are rejected; use shell for non-text data, and use glob or grep to locate files or content rather than guessing paths.",
		},
		func(ctx context.Context, req ReadRequest) (ReadResponse, error) {
			response, err := executor.Read(ctx, ReadInput{
				Path:     req.Path,
				Offset:   max(req.StartLine-1, 0),
				MaxLines: req.MaxLines,
			})
			if err != nil {
				return ReadResponse{}, lookupError("fs.read", req.Path, err)
			}
			return ReadResponse{
				Content:    response.Content,
				StartLine:  response.Offset + 1,
				EndLine:    response.Offset + response.Lines,
				TotalLines: response.TotalLines,
				Truncated:  response.Truncated,
			}, nil
		},
	)
	if err != nil {
		return nil, fmt.Errorf("fs.NewReadTool: %w", err)
	}
	return typed, nil
}
