package etl

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"

	"github.com/samber/lo"
)

const DefaultMaxSourceBytes int64 = 32 * 1024 * 1024

const maxSupportedSourceBytes = math.MaxInt64 - 1

var (
	ErrInvalidSourceBudget = errors.New("etl: invalid source budget")
	ErrNilSource           = errors.New("etl: source must not be nil")
	// ErrSourceConsumed reports a second Read of a source that can be read only
	// once.
	ErrSourceConsumed = errors.New("etl: source stream already consumed")
	// ErrSourceTooLarge reports a source that exceeds its [SourceBudget].
	ErrSourceTooLarge = errors.New("etl: source exceeds byte budget")
)

// SourceBudget limits how many bytes of a source a reader loads. The zero value
// selects [DefaultMaxSourceBytes].
type SourceBudget struct {
	maxBytes int64
}

func NewSourceBudget(maxBytes int64) (SourceBudget, error) {
	if maxBytes <= 0 || maxBytes > maxSupportedSourceBytes {
		return SourceBudget{}, fmt.Errorf(
			"%w: max bytes must be in [1, %d]",
			ErrInvalidSourceBudget,
			maxSupportedSourceBytes,
		)
	}
	return SourceBudget{maxBytes: maxBytes}, nil
}

func (s SourceBudget) MaxBytes() int64 {
	if s.maxBytes == 0 {
		return DefaultMaxSourceBytes
	}
	return s.maxBytes
}

// ReadAll returns the whole source, or [ErrSourceTooLarge] and no data. It
// checks ctx between reads, so only the source itself can interrupt a read that
// blocks.
func (s SourceBudget) ReadAll(ctx context.Context, source io.Reader) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if lo.IsNil(source) {
		return nil, ErrNilSource
	}
	maxBytes := s.MaxBytes()
	data, err := io.ReadAll(io.LimitReader(sourceReader{ctx: ctx, source: source}, maxBytes+1))
	if err = errors.Join(err, ctx.Err()); err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: maximum is %d bytes", ErrSourceTooLarge, maxBytes)
	}
	return data, nil
}

type sourceReader struct {
	ctx    context.Context
	source io.Reader
}

func (s sourceReader) Read(buffer []byte) (int, error) {
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	return s.source.Read(buffer)
}
