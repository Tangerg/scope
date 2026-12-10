package fs

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/tools/internal/toolinput"

	"github.com/samber/lo"

	toolcontract "github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/jsonschema"
	"github.com/Tangerg/scope/tools/internal/toolfunc"
)

const globToolName = "glob"

// GlobRequest narrows the executor's immutable authority to a relative subtree;
// Path can never replace or broaden that root.
type GlobRequest struct {
	Pattern    string `json:"pattern" jsonschema_description:"Doublestar path pattern, such as **/*.go or src/**/*.ts."`
	Path       string `json:"path,omitempty" jsonschema_description:"Directory to search under. Defaults to the workspace root."`
	IgnoreCase bool   `json:"ignore_case,omitzero" jsonschema_description:"Match path components case-insensitively. Default false."`
	MaxResults int    `json:"max_results,omitzero" jsonschema_description:"Maximum paths to return. Omit to use the executor default."`
}

func (g GlobRequest) Validate() error {
	return toolinput.Rejection(g.inputError())
}

func (g GlobRequest) inputError() error {
	_, err := g.resultLimit()
	return err
}

func (g GlobRequest) resultLimit() (int, error) {
	limit, err := searchResultLimit(g.MaxResults, defaultGlobMaxResults)
	if err != nil {
		return 0, err
	}
	if len(g.Pattern) < minimumPatternLength {
		return 0, ErrEmptyPattern
	}
	if err := validateGlobPattern(g.Pattern); err != nil {
		return 0, err
	}
	return limit, nil
}

type GlobResponse struct {
	Paths     []string `json:"paths"`
	Truncated bool     `json:"truncated,omitzero"`
}

func NewGlobTool(executor Globber) (toolcontract.Tool, error) {
	if lo.IsNil(executor) {
		return nil, ErrNilExecutor
	}
	typed, err := toolfunc.NewConcurrent(
		toolcontract.FuncConfig{
			Effect: toolcontract.EffectSafe,
			Name:   globToolName,
			Description: fmt.Sprintf("List file paths matching a doublestar pattern. Use patterns such as **/*.go or src/**/*.ts. "+
				"Use grep to search file contents. Omit max_results to use the default limit of %d paths.", defaultGlobMaxResults),
		},
		func(ctx context.Context, req GlobRequest) (GlobResponse, error) {
			response, err := executor.Glob(ctx, req)
			if err != nil {
				return GlobResponse{}, lookupError("fs.glob", req.Path, err)
			}
			return response, nil
		},
	)
	if err != nil {
		return nil, fmt.Errorf("fs.NewGlobTool: %w", err)
	}
	return typed, nil
}

func (GlobRequest) JSONSchemaConstraints() jsonschema.Constraints {
	return jsonschema.Constraints{Properties: map[string]jsonschema.Constraints{
		"pattern":     {MinLength: new(uint64(minimumPatternLength))},
		"max_results": {Minimum: new(float64(1)), Maximum: new(float64(maximumSearchResults))},
	}}
}
