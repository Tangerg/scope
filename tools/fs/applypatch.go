package fs

import (
	"context"
	_ "embed"
	jsonv2 "encoding/json/v2"
	"fmt"
	"slices"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/tools/internal/toolinput"
	"github.com/Tangerg/scope/tools/internal/toolresult"
)

const applyPatchToolName = "apply_patch"

//go:embed apply_patch.txt
var applyPatchDescription string

type ApplyPatchRequest struct {
	Patch string `json:"patch" jsonschema:"minLength=1" jsonschema_description:"Git-compatible unified text diff for regular files. Supports create, modify, delete, and rename operations; express moves with Git rename metadata. File type and permission changes are unsupported; new files use mode 100644 subject to the process umask."`
}

func (a ApplyPatchRequest) Validate() error {
	return toolinput.Rejection(a.inputError())
}

func (a ApplyPatchRequest) inputError() error {
	_, err := parseUnifiedPatch(a.Patch)
	return err
}

// ApplyPatchResponse lists the files that were changed, in that order, even
// when ApplyPatch returns an error. An interrupted move is listed as a created
// file.
type ApplyPatchResponse struct {
	Files []PatchFileResponse `json:"files"`
	Hunks int                 `json:"hunks"`
}

// PatchFileResponse is the change of one file. [LocalExecutor] returns paths
// relative to its root.
type PatchFileResponse struct {
	Path    string `json:"path"`
	Hunks   int    `json:"hunks"`
	Created bool   `json:"created,omitzero"`
	Deleted bool   `json:"deleted,omitzero"`
	// MovedFrom is the old path of a moved file.
	MovedFrom string `json:"moved_from,omitempty"`
}

var _ tool.Tool = (*ApplyPatchTool)(nil)

type applyPatchFunc = tool.Func[ApplyPatchRequest, ApplyPatchResponse]

type ApplyPatchTool struct{ applyPatchFunc }

func NewApplyPatchTool(executor PatchApplier) (*ApplyPatchTool, error) {
	if lo.IsNil(executor) {
		return nil, ErrNilExecutor
	}
	typed, err := tool.NewFunc(
		tool.FuncConfig{
			Name:        applyPatchToolName,
			Description: applyPatchDescription,
		},
		func(ctx context.Context, req ApplyPatchRequest) (ApplyPatchResponse, error) {
			response, err := executor.ApplyPatch(ctx, req)
			if err != nil {
				return ApplyPatchResponse{}, toolresult.Classify("fs: apply patch", response, err, ErrMutationRejected)
			}
			return response, nil
		},
	)
	if err != nil {
		return nil, fmt.Errorf("fs: build apply_patch tool: %w", err)
	}
	return &ApplyPatchTool{typed}, nil
}

// MutationPaths implements [MutationPathReporter]. It returns both files of a
// rename, and every file once, in sorted order. It reads the paths of a Git
// header as Git does, and drops one leading a/ or b/ from a traditional ---/+++
// header.
func (a *ApplyPatchTool) MutationPaths(arguments []byte) ([]string, error) {
	var request ApplyPatchRequest
	if err := jsonv2.Unmarshal(arguments, &request, jsonv2.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("fs: decode mutation paths: %w", err)
	}
	parsed, err := parseUnifiedPatch(request.Patch)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, file := range parsed.files {
		paths = append(paths, file.touches()...)
	}
	slices.Sort(paths)
	return slices.Compact(paths), nil
}
