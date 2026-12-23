package vectorstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"sync"
	"time"

	"github.com/Tangerg/scope/core/vectorstore/filter"
)

// ScanRequest permits a store to read its whole source for the documents that
// match Filter. A source that exceeds the budget returns no documents.
type ScanRequest struct {
	Budget ScanBudget
	Filter filter.Predicate
}

func (s ScanRequest) Validate() error {
	if err := s.Budget.Validate(); err != nil {
		return err
	}
	if !s.Filter.IsZero() {
		return s.Filter.Validate()
	}
	return nil
}

// ScanBudget permits one complete read of the source. MaxRecords and MaxBytes
// count every record read, also those that do not match. The package of an
// adapter states what it counts as bytes and how consistent its scan is.
type ScanBudget struct {
	MaxRecords int
	MaxBytes   int64
	Timeout    time.Duration
}

var ErrScanBudget = errors.New("vectorstore: complete scan exceeds the authorized budget")

func (s ScanBudget) Validate() error {
	if s.MaxRecords <= 0 || s.MaxRecords == math.MaxInt || s.MaxBytes <= 0 || s.MaxBytes == math.MaxInt64 || s.Timeout <= 0 {
		return fmt.Errorf("%w: scan requires positive finite record, byte, and time budgets", ErrInvalidOptions)
	}
	return nil
}

// ScanMeter tracks what a scan may still read. It is safe for concurrent
// readers. The scan that began it must call End.
type ScanMeter struct {
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	records int
	bytes   int64
}

// Begin starts the timeout of a new scan.
func (s ScanBudget) Begin(ctx context.Context) (*ScanMeter, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeoutCause(ctx, s.Timeout, ErrScanBudget)
	return &ScanMeter{ctx: ctx, cancel: cancel, records: s.MaxRecords, bytes: s.MaxBytes}, nil
}

func (s *ScanMeter) Context() context.Context { return s.ctx }

// End releases the timer and returns the error of the scan. An error after the
// timeout elapsed becomes [ErrScanBudget], whatever the driver made of the
// expired context. A scan that completed stays complete.
func (s *ScanMeter) End(err error) error {
	elapsed := errors.Is(context.Cause(s.ctx), ErrScanBudget)
	s.cancel()
	if err == nil || !elapsed || errors.Is(err, ErrScanBudget) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrScanBudget, err)
}

// ReadLimit is the number of records to request at most: one more than the
// budget allows, so that a source beyond the budget fails instead of being cut
// short.
func (s *ScanMeter) ReadLimit() int { s.mu.Lock(); defer s.mu.Unlock(); return s.records + 1 }

// Charge charges one record of n bytes. Call it before decoding or filtering
// the record. A charge that fails changes nothing.
func (s *ScanMeter) Charge(n int64) error {
	return s.ChargePage(1, n)
}

// ChargePage charges several records with n bytes together.
func (s *ScanMeter) ChargePage(records int, n int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return context.Cause(s.ctx)
	}
	if n < 0 || records < 0 || s.records < records || s.bytes < n {
		return ErrScanBudget
	}
	s.records -= records
	s.bytes -= n
	return nil
}

// Reader charges the bytes of page as they are read and fails once they exceed
// the budget. The caller charges the records after decoding them.
func (s *ScanMeter) Reader(page io.Reader) io.Reader {
	return &meteredReader{meter: s, page: page}
}

type meteredReader struct {
	meter *ScanMeter
	page  io.Reader
}

func (m *meteredReader) Read(p []byte) (int, error) {
	n, err := m.page.Read(p)
	if chargeErr := m.meter.ChargePage(0, int64(n)); chargeErr != nil {
		return n, chargeErr
	}
	return n, err
}
