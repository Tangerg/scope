package interaction

import (
	"cmp"
	"context"
	"fmt"
	"reflect"
	"slices"
	"sync"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/metering"
)

type auxiliaryUsage struct {
	mu      sync.Mutex
	records map[string]metering.Receipt
}

func recordAuxiliary(ctx context.Context) (context.Context, *auxiliaryUsage) {
	usage := new(auxiliaryUsage)
	return metering.WithRecorder(ctx, usage.record), usage
}

func (a *auxiliaryUsage) record(receipt metering.Receipt) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if previous, found := a.records[receipt.ID]; found && !reflect.DeepEqual(previous, receipt) {
		return fmt.Errorf("%w: conflicting usage receipt", ErrInvalidProtocol)
	}
	if a.records == nil {
		a.records = make(map[string]metering.Receipt)
	}
	a.records[receipt.ID] = receipt
	return nil
}

func (a *auxiliaryUsage) receipts() []metering.Receipt {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.records) == 0 {
		return nil
	}
	receipts := make([]metering.Receipt, 0, len(a.records))
	for _, receipt := range a.records {
		receipts = append(receipts, receipt)
	}
	slices.SortFunc(receipts, func(a, b metering.Receipt) int {
		return cmp.Compare(a.ID, b.ID)
	})
	return receipts
}

func cloneReceipts(receipts []metering.Receipt) []metering.Receipt {
	cloned := slices.Clone(receipts)
	for i := range cloned {
		cloned[i] = cloned[i].Clone()
	}
	return cloned
}

func validateReceipts(receipts []metering.Receipt) error {
	for index, receipt := range receipts {
		if err := receipt.Validate(); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidProtocol, err)
		}
		if index > 0 && receipts[index-1].ID >= receipt.ID {
			return fmt.Errorf("%w: usage receipts require unique ordered identities", ErrInvalidProtocol)
		}
	}
	return nil
}

// DecodePreparationReceipts returns the usage recorded during one attempt
// to prepare context, even when the preparation itself did not succeed.
func DecodePreparationReceipts(outcome run.Settlement) ([]metering.Receipt, error) {
	switch outcome.Status() {
	case run.SettlementStatusSucceeded:
		details, err := operationPrepare.decodeResult(outcome.Payload())
		return details.Receipts, err
	case run.SettlementStatusUnknown:
		if _, interrupted := outcome.Interruption(); interrupted {
			return nil, nil
		}
		details, err := outcome.Payload().Decode[dispatchUncertainty]()
		if err != nil {
			return nil, err
		}
		if _, err := details.diagnostic(); err != nil {
			return nil, err
		}
		if details.Preparation == "" {
			return nil, ErrInvalidProtocol
		}
		return details.Receipts, nil
	case run.SettlementStatusFailed:
		evidence, err := operationPrepare.failedEvidence(outcome)
		return evidence.Receipts, err
	}
	return nil, ErrInvalidProtocol
}
