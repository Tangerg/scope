package contextreader

import (
	"context"
	"errors"
	"io"
)

type Reader struct {
	ctx    context.Context
	source io.Reader
}

func New(ctx context.Context, source io.Reader) Reader {
	return Reader{ctx: ctx, source: source}
}

func (r Reader) Read(buffer []byte) (int, error) {
	if cause := context.Cause(r.ctx); cause != nil {
		return 0, cause
	}
	read, err := r.source.Read(buffer)
	if cause := context.Cause(r.ctx); cause != nil {
		return read, errors.Join(err, cause)
	}
	return read, err
}
