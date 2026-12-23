package fs

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	slashpath "path"
	"path/filepath"
	"sync"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/Tangerg/scope/tools/textread"
)

const (
	defaultDirectoryMode os.FileMode = 0o755
	defaultFileMode      os.FileMode = 0o644
)

// LocalExecutor works on one local directory, which no path can leave. It takes
// paths literally and expands neither ~ nor variables.
//
//   - Read turns CRLF into LF and drops a UTF-8 byte order mark. Write and Edit
//     restore both in a file that had them.
//   - Changes run one after the other. They follow a symbolic link to a
//     directory, but refuse to change a symbolic link to a file.
//   - Glob does not follow symbolic links to directories.
//   - Grep skips hidden entries, symbolic links, and binary files, and does not
//     consult ignore files.
type LocalExecutor struct {
	rootPath string
	root     *os.Root

	mutations sync.Mutex
}

// NewLocalExecutor opens its own handle on the directory of root, whose Name
// must be absolute. The caller closes both the executor and root.
func NewLocalExecutor(root *os.Root) (*LocalExecutor, error) {
	if root == nil {
		return nil, ErrInvalidRoot
	}
	if !filepath.IsAbs(root.Name()) {
		return nil, fmt.Errorf("%w: root name must be absolute", ErrInvalidRoot)
	}
	directory, err := root.OpenRoot(".")
	if err != nil {
		return nil, fmt.Errorf("fs.NewLocalExecutor: acquire root %q: %w", root.Name(), err)
	}
	return &LocalExecutor{rootPath: filepath.Clean(root.Name()), root: directory}, nil
}

// Close refuses new operations. Operations in progress may finish.
func (l *LocalExecutor) Close() error { return l.root.Close() }

func (l *LocalExecutor) authorize(path string, allowRoot bool) (string, error) {
	if l == nil {
		return "", ErrNilExecutor
	}
	if path == "" {
		if allowRoot {
			return ".", nil
		}
		return "", ErrEmptyPath
	}
	if filepath.IsAbs(path) {
		relative, err := filepath.Rel(l.rootPath, filepath.Clean(path))
		if err != nil {
			return "", fmt.Errorf("fs: resolve %q beneath root: %w", path, err)
		}
		path = relative
	}
	path = filepath.Clean(path)
	if !filepath.IsLocal(path) || (!allowRoot && path == ".") {
		return "", fmt.Errorf("%w: %q", ErrPathOutsideRoot, path)
	}
	return path, nil
}

func (l *LocalExecutor) openRoot() (*os.Root, error) {
	if l == nil {
		return nil, ErrNilExecutor
	}
	root, err := l.root.OpenRoot(".")
	if err != nil {
		return nil, fmt.Errorf("fs: open executor root %q: %w", l.rootPath, err)
	}
	return root, nil
}

// Read may run during a change and then sees the file either before or after
// it.
func (l *LocalExecutor) Read(ctx context.Context, in ReadInput) (_ ReadOutput, err error) {
	if err = in.validate(); err != nil {
		return ReadOutput{}, err
	}
	path, err := l.authorize(in.Path, false)
	if err != nil {
		return ReadOutput{}, err
	}
	root, err := l.openRoot()
	if err != nil {
		return ReadOutput{}, err
	}
	defer func() {
		err = errors.Join(err, root.Close())
	}()
	file, info, err := openRegularRootFile(ctx, root, path)
	if err != nil {
		return ReadOutput{}, err
	}
	defer func() {
		err = errors.Join(err, file.Close())
	}()

	limits := in.resolvedLimits()
	if info.Size() > limits.inputBytes {
		return ReadOutput{}, fmt.Errorf("%w: %s uses %d bytes; limit is %d", ErrFileTooLarge, in.Path, info.Size(), limits.inputBytes)
	}
	digest := sha256.New()
	result, err := textread.Scan(ctx, io.TeeReader(file, digest), textread.Options{
		InputBytes: limits.inputBytes, LineBytes: limits.lineBytes,
		OutputBytes: limits.outputBytes, Offset: in.Offset, MaxLines: in.MaxLines,
		PartialLine: in.PartialLine,
	})
	if err != nil {
		return ReadOutput{}, limits.scanError(in.Path, err)
	}
	return ReadOutput{
		SourceSHA256: [sha256.Size]byte(digest.Sum(nil)),
		Content:      result.Content, Offset: result.Offset, Lines: result.Lines,
		TotalLines: result.TotalLines, Truncated: result.Truncated(),
	}, nil
}

func (l *LocalExecutor) Write(ctx context.Context, in WriteRequest) (_ WriteResponse, err error) {
	committing := false
	defer func() {
		if err != nil && !committing {
			err = rejectedMutation{cause: err}
		}
	}()
	if validationErr := in.inputError(); validationErr != nil {
		return WriteResponse{}, validationErr
	}
	path, err := l.authorize(in.Path, false)
	if err != nil {
		return WriteResponse{}, err
	}
	root, err := l.openRoot()
	if err != nil {
		return WriteResponse{}, err
	}
	defer func() {
		err = errors.Join(err, root.Close())
	}()

	l.mutations.Lock()
	defer l.mutations.Unlock()
	target, err := openMutationTarget(root, path, true)
	if err != nil {
		return WriteResponse{}, err
	}
	defer func() { err = errors.Join(err, target.parent.Close()) }()
	if cause := context.Cause(ctx); cause != nil {
		return WriteResponse{}, cause
	}

	var mode *os.FileMode
	hadBOM, hadCRLF := false, false
	if info, statErr := target.parent.Stat(target.name); statErr == nil {
		mode = new(info.Mode().Perm())
		hadBOM, hadCRLF, err = detectRootFormat(ctx, target.parent, target.name)
		if err != nil {
			return WriteResponse{}, err
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return WriteResponse{}, statErr
	}

	out, err := sourceText{hadBOM: hadBOM, hadCRLF: hadCRLF}.restore(in.Content)
	if err != nil {
		return WriteResponse{}, err
	}
	committing = true
	if err := target.write(ctx, out, mode); err != nil {
		return WriteResponse{}, err
	}
	return WriteResponse{BytesWritten: len(out)}, nil
}

func (l *LocalExecutor) Edit(ctx context.Context, in EditRequest) (_ EditResponse, err error) {
	committing := false
	defer func() {
		if err != nil && !committing {
			err = rejectedMutation{cause: err}
		}
	}()
	if validationErr := in.inputError(); validationErr != nil {
		return EditResponse{}, validationErr
	}
	path, err := l.authorize(in.Path, false)
	if err != nil {
		return EditResponse{}, err
	}
	root, err := l.openRoot()
	if err != nil {
		return EditResponse{}, err
	}
	defer func() {
		err = errors.Join(err, root.Close())
	}()

	l.mutations.Lock()
	defer l.mutations.Unlock()
	target, err := openMutationTarget(root, path, false)
	if err != nil {
		return EditResponse{}, err
	}
	defer func() { err = errors.Join(err, target.parent.Close()) }()

	source, err := target.readText(ctx)
	if err != nil {
		return EditResponse{}, err
	}
	updated, replacements, err := in.operation().apply(source.text, in.Path)
	if err != nil {
		return EditResponse{}, err
	}

	out, err := source.restore(updated)
	if err != nil {
		return EditResponse{}, err
	}
	committing = true
	if err := target.write(ctx, out, &source.mode); err != nil {
		return EditResponse{}, err
	}
	return EditResponse{Replacements: replacements}, nil
}

func (l *LocalExecutor) Grep(ctx context.Context, in GrepRequest) (_ GrepResponse, err error) {
	base, err := l.authorize(in.Path, true)
	if err != nil {
		return GrepResponse{}, err
	}
	root, err := l.openRoot()
	if err != nil {
		return GrepResponse{}, err
	}
	defer func() {
		err = errors.Join(err, root.Close())
	}()
	search, err := newGrepSearch(ctx, root, in)
	if err != nil {
		return GrepResponse{}, err
	}
	info, err := root.Stat(base)
	if err != nil {
		return GrepResponse{}, err
	}
	if !info.Mode().IsRegular() && !info.IsDir() {
		return GrepResponse{}, fmt.Errorf("fs.LocalExecutor.Grep: %s: unsupported file mode %s", in.Path, info.Mode().Type())
	}
	if err = errors.Join(search.run(base, info.IsDir()), ctx.Err()); err != nil {
		return GrepResponse{}, fmt.Errorf("fs.LocalExecutor.Grep: %w", err)
	}
	return search.response, nil
}

func (l *LocalExecutor) Glob(ctx context.Context, in GlobRequest) (_ GlobResponse, err error) {
	if contextErr := ctx.Err(); contextErr != nil {
		return GlobResponse{}, contextErr
	}
	maxResults, err := in.resultLimit()
	if err != nil {
		return GlobResponse{}, err
	}
	base, err := l.authorize(in.Path, true)
	if err != nil {
		return GlobResponse{}, err
	}
	root, err := l.openRoot()
	if err != nil {
		return GlobResponse{}, err
	}
	defer func() {
		err = errors.Join(err, root.Close())
	}()
	info, err := root.Stat(base)
	if err != nil {
		return GlobResponse{}, err
	}
	if !info.IsDir() {
		return GlobResponse{}, fmt.Errorf("fs.LocalExecutor.Glob: %s is not a directory", in.Path)
	}
	directory, err := root.OpenRoot(base)
	if err != nil {
		return GlobResponse{}, err
	}
	defer func() {
		err = errors.Join(err, directory.Close())
	}()

	options := []doublestar.GlobOption{
		doublestar.WithFilesOnly(),
		doublestar.WithNoFollow(),
		doublestar.WithFailOnIOErrors(),
	}
	if in.IgnoreCase {
		options = append(options, doublestar.WithCaseInsensitive())
	}
	matches := sortedPathSet{limit: maxResults}
	pattern := slashpath.Clean(filepath.ToSlash(in.Pattern))
	err = doublestar.GlobWalk(globFilesystem{FS: directory.FS(), ctx: ctx}, pattern, func(name string, _ fs.DirEntry) error {
		if contextErr := ctx.Err(); contextErr != nil {
			return contextErr
		}
		matches.add(filepath.Join(base, filepath.FromSlash(name)))
		return nil
	}, options...)
	if err = errors.Join(err, ctx.Err()); err != nil {
		return GlobResponse{}, fmt.Errorf("fs.LocalExecutor.Glob: %w", err)
	}
	return GlobResponse{Paths: matches.paths, Truncated: matches.truncated}, nil
}

func (l *LocalExecutor) ApplyPatch(ctx context.Context, in ApplyPatchRequest) (_ ApplyPatchResponse, err error) {
	committing := false
	defer func() {
		if err != nil && !committing {
			err = rejectedMutation{cause: err}
		}
	}()
	parsed, err := parseUnifiedPatch(in.Patch)
	if err != nil {
		return ApplyPatchResponse{}, err
	}
	resolved, err := l.resolvePatch(parsed)
	if err != nil {
		return ApplyPatchResponse{}, err
	}
	root, err := l.openRoot()
	if err != nil {
		return ApplyPatchResponse{}, err
	}
	defer func() {
		err = errors.Join(err, root.Close())
	}()

	l.mutations.Lock()
	defer l.mutations.Unlock()
	targets := make(patchTargets)
	defer func() { err = errors.Join(err, targets.close()) }()
	if err = targets.open(root, resolved.files); err != nil {
		return ApplyPatchResponse{}, err
	}
	prepared := make([]preparedPatch, len(resolved.files))
	for i, file := range resolved.files {
		if prepared[i], err = file.prepare(ctx, targets); err != nil {
			return ApplyPatchResponse{}, err
		}
	}
	if err = ctx.Err(); err != nil {
		return ApplyPatchResponse{}, err
	}
	committing = true
	return commitPatches(ctx, prepared)
}

func commitPatches(ctx context.Context, prepared []preparedPatch) (ApplyPatchResponse, error) {
	var out ApplyPatchResponse
	for _, file := range prepared {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		result, err := file.commit(ctx)
		if result.Path != "" {
			out.Files = append(out.Files, result)
			out.Hunks += result.Hunks
		}
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

func (l *LocalExecutor) resolvePatch(patch unifiedPatch) (unifiedPatch, error) {
	resolved := unifiedPatch{files: make([]filePatch, len(patch.files))}
	for index, file := range patch.files {
		var err error
		if file.oldPath != "" {
			file.oldPath, err = l.authorize(file.oldPath, false)
			if err != nil {
				return unifiedPatch{}, err
			}
		}
		if file.newPath != "" {
			file.newPath, err = l.authorize(file.newPath, false)
			if err != nil {
				return unifiedPatch{}, err
			}
		}
		if err := file.validate(); err != nil {
			return unifiedPatch{}, err
		}
		resolved.files[index] = file
	}
	if err := resolved.validatePaths(); err != nil {
		return unifiedPatch{}, err
	}
	return resolved, nil
}
