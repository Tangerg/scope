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

// AuxiliaryReceipts projects evidence from the committed settlement of an
// Interaction dispatcher Effect, including attempts with uncertain outcomes.
func AuxiliaryReceipts(effect run.Effect, record run.EffectSettled) ([]metering.Receipt, error) {
	if effect.Target() != run.EffectTargetDispatcher {
		return nil, nil
	}
	intent, err := decodeEffect(effect.Payload())
	if err != nil {
		return nil, err
	}
	op := intent.operation()
	if _, recorded, err := runtimeUncertainty(record); recorded || err != nil {
		return nil, err
	}
	outcome := record.Outcome
	switch outcome.Status() {
	case run.SettlementStatusSucceeded:
		details, err := op.decodeResult(outcome.Payload())
		return details.Receipts, err
	case run.SettlementStatusUnknown:
		details, err := outcome.Payload().Decode[dispatchUncertainty]()
		if err != nil {
			return nil, err
		}
		if _, err := details.diagnostic(); err != nil {
			return nil, err
		}
		if op == operationPrepare && details.Preparation == "" || op == operationModelCall && details.Model == nil || op == operationToolCall && details.Tool == nil {
			return nil, ErrInvalidProtocol
		}
		return details.Receipts, nil
	case run.SettlementStatusFailed:
		evidence, err := op.failedEvidence(outcome)
		return evidence.Receipts, err
	}
	return nil, nil
}
