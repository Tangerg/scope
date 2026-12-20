package trajectory

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/metering"
)

type UsageEntry struct {
	EffectID run.EffectID
	Receipt  metering.Receipt
}

type UsageReport struct {
	Entries     []UsageEntry
	KnownTokens int64
	Missing     int
}

// A receipt ID identifies one charge, even across several attempts.
type usageLedger map[string]*UsageEntry

// The identity index is needed only while reconciling the log. Retain
// the ordered values for all subsequent reads.
func (u usageLedger) entries(paths processPaths) []*UsageEntry {
	var entries []*UsageEntry
	entries = slices.Grow(entries, len(u))
	for _, entry := range u {
		entries = append(entries, entry)
	}
	slices.SortFunc(entries, func(left, right *UsageEntry) int {
		if order := paths.compare(left.EffectID, right.EffectID); order != 0 {
			return order
		}
		return cmp.Compare(left.Receipt.ID, right.Receipt.ID)
	})
	return entries
}

func (u usageLedger) recordReceipts(effect run.EffectID, receipts []metering.Receipt) error {
	for _, receipt := range receipts {
		if previous, found := u[receipt.ID]; found {
			if previous.Receipt != receipt {
				return fmt.Errorf("%w: conflicting evidence for one usage receipt", ErrInvalidTrajectory)
			}
			continue
		}
		u[receipt.ID] = &UsageEntry{EffectID: effect, Receipt: receipt}
	}
	return nil
}

// Only a later settlement of the same logical call can update a generation.
// An auxiliary receipt may also have Source Generation, so its label never
// proves ownership of the charge.
func (u usageLedger) recordGeneration(call ModelCall, settlement interaction.ModelSettlement) error {
	receipt := metering.GenerationReceipt(call.EffectID.String(), settlement.Response)
	if prior, found := u[receipt.ID]; found {
		if call.Settlement == nil {
			return fmt.Errorf("%w: usage receipt %q already belongs to another call", ErrInvalidTrajectory, receipt.ID)
		}
		// Investigation can supply an answer without re-reporting its metadata.
		receipt.Model = cmp.Or(receipt.Model, prior.Receipt.Model)
		if receipt.Counts == (metering.Counts{}) {
			receipt.Counts = prior.Receipt.Counts
		}
	}
	if settlement.Outcome == interaction.ModelOutcomeNotExecuted {
		delete(u, receipt.ID)
		return nil
	}
	u[receipt.ID] = &UsageEntry{EffectID: call.EffectID, Receipt: receipt}
	return nil
}
