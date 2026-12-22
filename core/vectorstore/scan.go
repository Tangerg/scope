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

// ScanRequest grants document enumeration, without a ranking vector or TopK.
// It never authorizes an implicit fallback from a native query. Backends must
// return no partial matches when the source exceeds the budget.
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

// ScanBudget is an explicit Host grant for a complete source read. Native query
// must never infer this grant from a filter. Every observed record counts,
// including nonmatches, and a scan that exhausts its grant or fails returns no
// partial result. Each adapter documents what it measures as source bytes and
// the consistency of its scan.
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

// ScanMeter tracks the host's remaining grant for one scan, including across
// concurrent native readers. The scan that began it must End it.
// Charge records one observed source record; adapters must bound native pages
// separately when their protocol can fetch more than one record at a time.
type ScanMeter struct {
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	records int
	bytes   int64
}

// Begin starts a fresh meter and deadline; it does not modify the grant.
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

// End releases the deadline and decides how the scan ended. A failure after the
// grant elapsed is ErrScanBudget whatever a driver made of the expired context,
// so the host can tell its grant from its own deadline. A scan that completed
// stays complete.
func (s *ScanMeter) End(err error) error {
	elapsed := errors.Is(context.Cause(s.ctx), ErrScanBudget)
	s.cancel()
	if err == nil || !elapsed || errors.Is(err, ErrScanBudget) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrScanBudget, err)
}

// ReadLimit is the most records a native read may request: one past the
// remaining grant, so a source that exceeds the grant is refused, not truncated.
func (s *ScanMeter) ReadLimit() int { s.mu.Lock(); defer s.mu.Unlock(); return s.records + 1 }

// Charge checks the deadline and atomically charges one record and its native
// bytes before decoding, filtering or retaining it. No partial debit occurs.
func (s *ScanMeter) Charge(n int64) error {
	return s.ChargePage(1, n)
}

// ChargePage debits native rows and bytes together.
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

// Reader charges a native page's bytes as they arrive, for protocols that count
// wire bytes. Reading fails once they exceed the grant, so an oversized page is
// not buffered first; its records are charged after it is decoded.
func (s *ScanMeter) Reader(page io.Reader) io.Reader {
	return &meteredReader{meter: s, page: page}
}

type meteredReader struct {
	meter *ScanMeter
	page  io.Reader
}

// Read returns the received bytes beside a refused charge, because a partial
// page can still name a server cursor its caller must release.
func (m *meteredReader) Read(p []byte) (int, error) {
	n, err := m.page.Read(p)
	if chargeErr := m.meter.ChargePage(0, int64(n)); chargeErr != nil {
		return n, chargeErr
	}
	return n, err
}
