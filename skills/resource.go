package skills

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"

	"github.com/samber/lo"
)

// ResourceOpener opens the resources of skills.
type ResourceOpener interface {
	// OpenResource opens the regular file at the path resource below the
	// directory of the skill, and the caller closes it. It refuses a path that
	// leads out of the directory. An absent skill is an [ErrSkillNotFound], and
	// an absent resource only an [fs.ErrNotExist].
	OpenResource(ctx context.Context, name, resource string) (fs.File, error)
}

// ReadResource returns at most maxBytes of a resource and reports whether the
// resource is longer.
func ReadResource(
	ctx context.Context,
	src ResourceOpener,
	name string,
	resource string,
	maxBytes int64,
) ([]byte, bool, error) {
	if lo.IsNil(src) {
		return nil, false, ErrNilSource
	}
	if err := ValidateResourceRequest(name, resource); err != nil {
		return nil, false, err
	}
	if maxBytes <= 0 || maxBytes > maxBoundedReadBytes {
		return nil, false, fmt.Errorf("%w: max bytes must be positive and safely bounded", ErrInvalidLimit)
	}
	operation := fmt.Sprintf("read resource %q/%q", name, resource)
	if err := contextError(ctx, operation); err != nil {
		return nil, false, err
	}
	file, err := src.OpenResource(ctx, name, resource)
	file, err = receivedResourceFile(ctx, operation, name, resource, file, err)
	if err != nil {
		return nil, false, err
	}
	data, truncated, err := readBounded(ctx, file, maxBytes)
	closeErr := file.Close()
	err = errors.Join(
		resourceIOError("read", name, resource, err),
		resourceIOError("close", name, resource, closeErr),
		contextError(ctx, operation),
	)
	if err != nil {
		return nil, false, err
	}
	return data, truncated, nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (c contextReader) Read(buffer []byte) (int, error) {
	if err := contextError(c.ctx, "read"); err != nil {
		return 0, err
	}
	read, err := c.reader.Read(buffer)
	if contextErr := contextError(c.ctx, "read"); contextErr != nil {
		return read, errors.Join(err, contextErr)
	}
	return read, err
}

func readBounded(ctx context.Context, reader io.Reader, maxBytes int64) ([]byte, bool, error) {
	limited := io.LimitReader(contextReader{ctx: ctx, reader: reader}, maxBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > maxBytes {
		return data[:maxBytes], true, nil
	}
	return data, false, nil
}

func receivedResourceFile(
	ctx context.Context,
	operation string,
	name string,
	resource string,
	file fs.File,
	err error,
) (fs.File, error) {
	err = errors.Join(err, contextError(ctx, operation))
	if err != nil {
		return nil, errors.Join(err, closeResourceFile(ctx, name, resource, file))
	}
	if lo.IsNil(file) {
		return nil, fmt.Errorf("skills: %s: %w", operation, ErrNilResourceFile)
	}
	return file, nil
}

func checkedResourceFile(ctx context.Context, operation, name, resource string, file fs.File, err error) (fs.File, error) {
	file, err = receivedResourceFile(ctx, operation, name, resource, file, err)
	if err != nil {
		return nil, err
	}
	info, statErr := file.Stat()
	statErr = errors.Join(resourceIOError("stat", name, resource, statErr), contextError(ctx, operation))
	if statErr != nil {
		return nil, errors.Join(
			statErr,
			closeResourceFile(ctx, name, resource, file),
		)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.Join(
			fmt.Errorf("skills: %s: %w: mode %s", operation, ErrResourceNotRegular, info.Mode().Type()),
			closeResourceFile(ctx, name, resource, file),
		)
	}
	return file, nil
}

func closeResourceFile(ctx context.Context, name, resource string, file fs.File) error {
	if lo.IsNil(file) {
		return nil
	}
	return errors.Join(
		resourceIOError("close", name, resource, file.Close()),
		contextError(ctx, "close resource"),
	)
}

func resourceIOError(operation, name, resource string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("skills: %s resource %q/%q: %w", operation, name, resource, err)
}

// ValidateResourceRequest returns an error if name or resource cannot name a
// resource. [ReadResource] checks this too; call it first to tell an invalid
// request from a failed read.
func ValidateResourceRequest(name, resource string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	return validateResourcePath(resource)
}

func validateResourcePath(resource string) error {
	if resource == "." || !fs.ValidPath(resource) || strings.ContainsRune(resource, '\\') {
		return fmt.Errorf("%w: %q", ErrResourcePath, resource)
	}
	return nil
}
