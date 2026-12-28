package fs

import (
	"cmp"
	"context"
	"crypto/sha256"
	jsonv2 "encoding/json/v2"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Tangerg/scope/tools/textread"

	"github.com/Tangerg/scope/tools/content"
)

// Reader is the backend of [NewReadTool].
type Reader interface {
	Read(ctx context.Context, in ReadInput) (ReadOutput, error)
}

// Writer is the backend of [NewWriteTool].
type Writer interface {
	Write(ctx context.Context, request WriteRequest) (WriteResponse, error)
}

// Editor is the backend of [NewEditTool]. An edit must not interleave with
// another change that the backend makes.
type Editor interface {
	Edit(ctx context.Context, request EditRequest) (EditResponse, error)
}

// PatchApplier is the backend of [NewApplyPatchTool]. It checks the whole patch
// before it changes a file, but a failure after that can leave some files
// changed. It changes only the files that [ApplyPatchTool.MutationPaths]
// returns.
type PatchApplier interface {
	ApplyPatch(ctx context.Context, request ApplyPatchRequest) (ApplyPatchResponse, error)
}

// MutationPathReporter is implemented by the tools that change files. It
// returns the files a call would change, without any I/O, so that a host can
// lock or approve them first. Paths are cleaned, and relative to the root of
// the backend unless absolute.
type MutationPathReporter interface {
	MutationPaths(arguments []byte) ([]string, error)
}

var (
	_ MutationPathReporter = (*WriteTool)(nil)
	_ MutationPathReporter = (*EditTool)(nil)
	_ MutationPathReporter = (*ApplyPatchTool)(nil)
)

func requestedPath[R interface{ Validate() error }](arguments []byte, path func(R) string) ([]string, error) {
	var request R
	if err := jsonv2.Unmarshal(arguments, &request, jsonv2.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("fs: decode mutation paths: %w", err)
	}
	if err := request.Validate(); err != nil {
		return nil, err
	}
	return []string{filepath.Clean(path(request))}, nil
}

// Globber is the backend of [NewGlobTool].
type Globber interface {
	Glob(ctx context.Context, request GlobRequest) (GlobResponse, error)
}

// Grepper is the backend of [NewGrepTool].
type Grepper interface {
	Grep(ctx context.Context, request GrepRequest) (GrepResponse, error)
}

// ReadInput selects the lines after the first Offset, at most MaxLines or, if
// that is zero, all of them. A byte limit of zero selects the default of the
// backend. PartialLine allows the last line to be cut where MaxOutputBytes is
// reached.
type ReadInput struct {
	Path           string
	Offset         int
	MaxLines       int
	MaxInputBytes  int64
	MaxLineBytes   int
	MaxOutputBytes int
	PartialLine    bool
}

func (r ReadInput) validate() error {
	if r.Offset < 0 || r.MaxLines < 0 || r.MaxInputBytes < 0 || r.MaxLineBytes < 0 || r.MaxOutputBytes < 0 {
		return invalidInputf("read limits must not be negative")
	}
	return nil
}

func (r ReadInput) resolvedLimits() readLimits {
	return readLimits{
		inputBytes:  cmp.Or(r.MaxInputBytes, defaultReadInputBytes),
		lineBytes:   cmp.Or(r.MaxLineBytes, defaultReadLineBytes),
		outputBytes: cmp.Or(r.MaxOutputBytes, defaultReadOutputBytes),
	}
}

// ReadOutput holds the Lines lines after the first Offset of a file that has
// TotalLines.
type ReadOutput struct {
	// SourceSHA256 is the digest of the whole file as it is stored.
	SourceSHA256 [sha256.Size]byte
	Content      string
	Offset       int
	Lines        int
	TotalLines   int
	Truncated    bool
}

type editOperation struct {
	OldString  string
	NewString  string
	ReplaceAll bool
}

func (e editOperation) validate() error {
	if e.OldString == "" {
		return invalidInputf("old_string must not be empty")
	}
	if e.OldString == e.NewString {
		return invalidInputf("new_string must differ from old_string")
	}
	for _, text := range []string{e.OldString, e.NewString} {
		if err := textread.Validate([]byte(text)); err != nil {
			return ErrBinaryFile
		}
	}
	return nil
}

func (e editOperation) apply(text, path string) (string, int, error) {
	if err := e.validate(); err != nil {
		return "", 0, err
	}
	occurrences := strings.Count(text, e.OldString)
	if occurrences == 0 {
		return "", 0, fmt.Errorf("old_string not found in %s", path)
	}
	if occurrences > 1 && !e.ReplaceAll {
		return "", 0, fmt.Errorf("old_string matches %d times in %s — set replace_all=true to confirm", occurrences, path)
	}
	return strings.ReplaceAll(text, e.OldString, e.NewString), occurrences, nil
}

type GrepOutputMode string

const (
	GrepOutputContent          GrepOutputMode = "content"
	GrepOutputFilesWithMatches GrepOutputMode = "files_with_matches"
	GrepOutputCount            GrepOutputMode = "count"
)

var grepOutputModeVocabulary = [...]GrepOutputMode{GrepOutputContent, GrepOutputFilesWithMatches, GrepOutputCount}

func (GrepOutputMode) JSONSchemaEnum() []string {
	values := make([]string, len(grepOutputModeVocabulary))
	for index, value := range grepOutputModeVocabulary {
		values[index] = string(value)
	}
	return values
}

func (g GrepOutputMode) Normalize() (GrepOutputMode, error) {
	if g == "" {
		g = GrepOutputContent
	}
	if !g.Valid() {
		return "", invalidInputf("invalid output_mode %q", g)
	}
	return g, nil
}

func (g GrepOutputMode) Valid() bool {
	return g == "" || slices.Contains(grepOutputModeVocabulary[:], g)
}

type GrepLineKind string

const (
	GrepLineMatch   GrepLineKind = "match"
	GrepLineContext GrepLineKind = "context"
)

func (g GrepLineKind) Valid() bool {
	return g == GrepLineMatch || g == GrepLineContext
}

func (g GrepLineKind) String() string { return string(g) }

type GrepLine struct {
	Path    string          `json:"path"`
	Line    int             `json:"line"` // 1-based
	Content content.Content `json:"content"`
	Kind    GrepLineKind    `json:"kind"`
}

type GrepFileCount struct {
	Path  string `json:"path"`
	Count int    `json:"count"`
}
