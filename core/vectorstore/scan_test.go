package vectorstore_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Tangerg/scope/core/vectorstore"
)

func TestScanMeterNeverGrantsTheSameBytesTwice(t *testing.T) {
	meter, err := (vectorstore.ScanBudget{MaxRecords: 9, MaxBytes: 12, Timeout: time.Minute}).Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var accepted atomic.Int32
	var wg sync.WaitGroup
	for range 15 {
		wg.Go(func() {
			chargeErr := meter.Charge(3)
			if chargeErr == nil {
				accepted.Add(1)
			} else if !errors.Is(chargeErr, vectorstore.ErrScanBudget) {
				t.Error(chargeErr)
			}
		})
	}
	wg.Wait()
	if accepted.Load() != 4 {
		t.Fatalf("accepted %d records", accepted.Load())
	}
	if err = meter.Charge(0); err != nil {
		t.Fatal("rejected bytes consumed remaining record grant", err)
	}
	if err = meter.End(nil); err != nil {
		t.Fatal(err)
	}
	if err = meter.Charge(0); err == nil {
		t.Fatal("ended scan still allows reads")
	}
}

func TestScanMeterDecidesHowAScanEnded(t *testing.T) {
	native := errors.New("native: context deadline exceeded")
	for _, test := range []struct {
		name     string
		grant    time.Duration
		caller   time.Duration
		cause    error
		overrun  bool
		reported bool
	}{
		{name: "elapsed grant", grant: time.Second, caller: time.Minute, cause: native, overrun: true, reported: true},
		{name: "completed after the grant elapsed", grant: time.Second, caller: time.Minute, reported: true},
		{name: "caller's own deadline", grant: time.Minute, caller: time.Second, cause: native},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), test.caller)
				defer cancel()
				meter, err := (vectorstore.ScanBudget{MaxRecords: 1, MaxBytes: 1, Timeout: test.grant}).Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				<-meter.Context().Done()
				if chargeErr := meter.Charge(0); chargeErr == nil || errors.Is(chargeErr, vectorstore.ErrScanBudget) != test.reported {
					t.Fatalf("Charge after the deadline = %v", chargeErr)
				}
				err = meter.End(test.cause)
				if !errors.Is(err, test.cause) || errors.Is(err, vectorstore.ErrScanBudget) != test.overrun {
					t.Fatalf("End = %v, want overrun %t", err, test.overrun)
				}
			})
		})
	}
}

func TestScanMeterReadLimitProvesAnExcess(t *testing.T) {
	meter, err := (vectorstore.ScanBudget{MaxRecords: 3, MaxBytes: 1, Timeout: time.Minute}).Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := meter.ChargePage(2, 0); err != nil {
		t.Fatal(err)
	}
	limit := meter.ReadLimit()
	if limit != 2 {
		t.Fatalf("read limit with one record left = %d", limit)
	}
	if err := meter.End(meter.ChargePage(limit, 0)); !errors.Is(err, vectorstore.ErrScanBudget) {
		t.Fatalf("a full page past the grant = %v", err)
	}
}

func TestScanMeterReaderChargesArrivingBytes(t *testing.T) {
	meter, err := (vectorstore.ScanBudget{MaxRecords: 1, MaxBytes: 10, Timeout: time.Minute}).Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if page, readErr := io.ReadAll(meter.Reader(strings.NewReader("123456"))); readErr != nil || string(page) != "123456" {
		t.Fatalf("page within the grant = %q, %v", page, readErr)
	}
	// The received prefix survives beside the refusal.
	page, err := io.ReadAll(meter.Reader(strings.NewReader("12345")))
	if !errors.Is(err, vectorstore.ErrScanBudget) || string(page) != "12345" {
		t.Fatalf("page past the grant = %q, %v", page, err)
	}
	if err := meter.Charge(4); err != nil {
		t.Fatalf("a refused page consumed the remaining grant: %v", err)
	}
}
