package fs

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/tools/internal/toolinput"
	"github.com/Tangerg/scope/tools/internal/toolresult"

	"github.com/samber/lo"

	toolcontract "github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/tools/textread"
)

const writeToolName = "write"

type WriteRequest struct {
	Path    string `json:"path" jsonschema:"minLength=1" jsonschema_description:"File path, absolute or relative to the workspace root. Parent directories are created automatically."`
	Content string `json:"content" jsonschema_description:"Complete text content for the file. Existing content is replaced. Must not contain NUL bytes."`
}

func (w WriteRequest) Validate() error {
	return toolinput.Rejection(w.inputError())
}

func (w WriteRequest) inputError() error {
	if w.Path == "" {
		return ErrEmptyPath
	}
	if err := textread.Validate([]byte(w.Content)); err != nil {
		return ErrBinaryFile
	}
	return nil
}

type WriteResponse struct {
	BytesWritten int `json:"bytes_written"`
}

type writeFunc = toolcontract.Func[WriteRequest, WriteResponse]

// WriteTool is the write tool; it reports the one file a call would replace.
type WriteTool struct{ writeFunc }

func (w *WriteTool) MutationPaths(arguments []byte) ([]string, error) {
	return requestedPath(arguments, func(request WriteRequest) string { return request.Path })
}

func NewWriteTool(executor Writer) (*WriteTool, error) {
	if lo.IsNil(executor) {
		return nil, ErrNilExecutor
	}
	typed, err := toolcontract.NewFunc(
		toolcontract.FuncConfig{
			Name: writeToolName,
			Description: "Create a file or replace the complete contents of an existing file. " +
				"Use edit for a targeted change to an existing file. Parent directories are created automatically.",
		},
		func(ctx context.Context, req WriteRequest) (WriteResponse, error) {
			response, err := executor.Write(ctx, req)
			if err != nil {
				return WriteResponse{}, toolresult.Classify("fs.write", response, err, ErrMutationRejected)
			}
			return response, nil
		},
	)
	if err != nil {
		return nil, fmt.Errorf("fs.NewWriteTool: %w", err)
	}
	return &WriteTool{typed}, nil
}
