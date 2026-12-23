package fs

import (
	"context"
	jsonv2 "encoding/json/v2"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/tools/internal/toolinput"
	"github.com/Tangerg/scope/tools/internal/toolresult"

	"github.com/samber/lo"

	toolcontract "github.com/Tangerg/scope/core/tool"
)

const applyPatchToolName = "apply_patch"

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

var _ toolcontract.Tool = (*ApplyPatchTool)(nil)

type applyPatchFunc = toolcontract.Func[ApplyPatchRequest, ApplyPatchResponse]

type ApplyPatchTool struct{ applyPatchFunc }

func NewApplyPatchTool(executor PatchApplier) (*ApplyPatchTool, error) {
	if lo.IsNil(executor) {
		return nil, ErrNilExecutor
	}
	typed, err := toolcontract.NewFunc(
		toolcontract.FuncConfig{
			Name: applyPatchToolName,
			Description: "Apply one Git-compatible unified diff across one or more files, including create, modify, delete, and rename operations. " +
				"Read existing files first so patch hunks reflect their current contents. Group coordinated multi-file changes in one patch. " +
				"Express moves with Git rename metadata. The patch must match exactly, and an existing rename destination is never overwritten." + `

Only regular-file text changes are supported. File type and permission changes,
symlinks, submodules, copies, and binary patches are rejected. New files use
mode 100644 subject to the process umask; existing permissions are preserved.

Prefer edit when the change is in one place: it takes the text to replace and
needs no line numbers and no counts. Reach for apply_patch when one call has to
change several files or several places at once, or create or delete a file.

The patch argument is plain Git unified diff text, without Markdown fences or
*** Begin Patch / *** Update File markers. Relative paths use the backend
filesystem root. Every hunk needs @@ -oldStart,oldCount +newStart,newCount @@: count
context and removed lines on the old side, context and added lines on the new
side. Prefix each context line with a space, removed line with -, and added
line with +. Include the final newline. Keep hunks small enough to count exactly.

Create notes.txt with one line:
` + "```diff\n" + `diff --git a/notes.txt b/notes.txt
new file mode 100644
--- /dev/null
+++ b/notes.txt
@@ -0,0 +1,1 @@
+first
` + "```\n" + `
After reading notes.txt, replace its line:
` + "```diff\n" + `diff --git a/notes.txt b/notes.txt
--- a/notes.txt
+++ b/notes.txt
@@ -1,1 +1,1 @@
-first
+second
` + "```\n" + `
After reading notes.txt, delete it:
` + "```diff\n" + `diff --git a/notes.txt b/notes.txt
deleted file mode 100644
--- a/notes.txt
+++ /dev/null
@@ -1,1 +0,0 @@
-second
` + "```",
		},
		func(ctx context.Context, req ApplyPatchRequest) (ApplyPatchResponse, error) {
			response, err := executor.ApplyPatch(ctx, req)
			if err != nil {
				return ApplyPatchResponse{}, toolresult.Classify("fs.apply_patch", response, err, ErrMutationRejected)
			}
			return response, nil
		},
	)
	if err != nil {
		return nil, fmt.Errorf("fs.NewApplyPatchTool: %w", err)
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
		return nil, fmt.Errorf("fs.apply_patch: decode mutation paths: %w", err)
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
