package fs

import (
	"context"
	"errors"
	"fmt"
	"os"
)

// Opening a FIFO for reading blocks until a writer opens it, unless O_NONBLOCK is set.
func openRegularRootFile(ctx context.Context, root *os.Root, path string) (*os.File, os.FileInfo, error) {
	if err := context.Cause(ctx); err != nil {
		return nil, nil, err
	}
	info, err := root.Stat(path)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("fs: %s: unsupported file mode %s", path, info.Mode().Type())
	}
	return openListedRootFile(ctx, root, path)
}

func openListedRootFile(ctx context.Context, root *os.Root, path string) (*os.File, os.FileInfo, error) {
	if err := context.Cause(ctx); err != nil {
		return nil, nil, err
	}
	file, err := root.OpenFile(path, regularReadFlags, 0)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("fs: %s: unsupported file mode %s", path, info.Mode().Type())
	}
	err = errors.Join(err, context.Cause(ctx))
	if err != nil {
		return nil, nil, errors.Join(err, file.Close())
	}
	return file, info, nil
}
