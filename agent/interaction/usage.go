package interaction

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/metering"
)

// UsageEntry attributes one usage receipt to the Effect that first reported it.
type UsageEntry struct {
	EffectID run.EffectID     `json:"effect_id"`
	Receipt  metering.Receipt `json:"receipt"`
}

type receiptSet map[string]metering.Receipt

func (r receiptSet) add(receipt metering.Receipt) (bool, error) {
	previous, found := r[receipt.ID]
	if found && previous != receipt {
		return false, fmt.Errorf("%w: conflicting usage receipt", ErrInvalidProtocol)
	}
	r[receipt.ID] = receipt
	return !found, nil
}

type auxiliaryUsage struct {
	mu       sync.Mutex
	reported receiptSet
}

func recordAuxiliary(ctx context.Context) (context.Context, *auxiliaryUsage) {
	usage := &auxiliaryUsage{reported: make(receiptSet)}
	return metering.NewRecorder(usage.record).WithContext(ctx), usage
}

func (a *auxiliaryUsage) record(receipt metering.Receipt) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, err := a.reported.add(receipt)
	return err
}

func (a *auxiliaryUsage) receipts() []metering.Receipt {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.SortedFunc(maps.Values(a.reported), func(a, b metering.Receipt) int {
		return cmp.Compare(a.ID, b.ID)
	})
}

func validateReceiptOrder(receipts []metering.Receipt) error {
	for i := 1; i < len(receipts); i++ {
		if receipts[i-1].ID >= receipts[i].ID {
			return fmt.Errorf("%w: usage receipts require unique ordered identities", ErrInvalidProtocol)
		}
	}
	return nil
}

// DecodePreparationReceipts returns the usage recorded during one attempt
// to prepare context, even when the preparation itself did not succeed.
func DecodePreparationReceipts(outcome run.Settlement) ([]metering.Receipt, error) {
	preparation, err := operationPrepare.read(outcome)
	return preparation.Receipts, err
}
