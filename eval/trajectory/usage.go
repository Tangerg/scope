package trajectory

import (
	"cmp"
	"fmt"
	"math"
	"reflect"
	"slices"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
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
// The ledger borrows admitted evidence from the owned recording.
type usageLedger map[string]UsageEntry

func (u usageLedger) entries() []UsageEntry {
	var entries []UsageEntry
	entries = slices.Grow(entries, len(u))
	for _, entry := range u {
		entry.Receipt = entry.Receipt.Clone()
		entries = append(entries, entry)
	}
	slices.SortFunc(entries, func(left, right UsageEntry) int {
		if order := left.EffectID.Compare(right.EffectID); order != 0 {
			return order
		}
		return cmp.Compare(left.Receipt.ID, right.Receipt.ID)
	})
	return entries
}

func (u usageLedger) summary() (UsageReport, error) {
	var report UsageReport
	for _, entry := range u {
		if entry.Receipt.Tokens == nil || entry.Receipt.InputUnknown || entry.Receipt.OutputUnknown {
			report.Missing++
		}
		if tokens := entry.Receipt.Tokens; tokens != nil {
			if tokens.TotalTokens() > math.MaxInt64-report.KnownTokens {
				return UsageReport{}, fmt.Errorf("%w: total model tokens overflow int64", ErrInvalidTrajectory)
			}
			report.KnownTokens += tokens.TotalTokens()
		}
	}
	return report, nil
}

func (u usageLedger) recordReceipts(effect run.EffectID, receipts []metering.Receipt) error {
	for _, receipt := range receipts {
		if previous, found := u[receipt.ID]; found {
			if !reflect.DeepEqual(previous.Receipt, receipt) {
				return fmt.Errorf("%w: conflicting evidence for one usage receipt", ErrInvalidTrajectory)
			}
			continue
		}
		u[receipt.ID] = UsageEntry{EffectID: effect, Receipt: receipt}
	}
	return nil
}

// An investigated settlement can resolve uncertainty without adding token
// counts. Keep any usage already observed for this exact model effect.
func (u usageLedger) recordGeneration(effect run.EffectID, settlement interaction.ModelSettlement) error {
	entry := generationUsage(effect, settlement.Response)
	id := entry.Receipt.ID
	prior, found := u[id]
	if found && (prior.EffectID != effect || prior.Receipt.Source != metering.Generation) {
		return fmt.Errorf("%w: usage receipt %q already belongs to another call", ErrInvalidTrajectory, id)
	}
	if entry.Receipt.Tokens == nil && prior.Receipt.Tokens != nil {
		return nil
	}
	if settlement.Outcome == interaction.ModelOutcomeNotExecuted {
		delete(u, id)
		return nil
	}
	u[id] = entry
	return nil
}

func generationUsage(effect run.EffectID, response *chat.Response) UsageEntry {
	r := metering.Receipt{ID: "generation:" + effect.String(), Source: metering.Generation}
	if response != nil && response.Metadata != nil {
		r.Model = response.Metadata.Model
		r.Tokens = response.Metadata.Usage
	}
	return UsageEntry{EffectID: effect, Receipt: r}
}
