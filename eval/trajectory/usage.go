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

// UsageReport retains known costs even when other calls lack counts. Assistant
// generation is derived from the committed response and auxiliary calls from
// their own receipts, including evidence recorded before reconciliation.
func (t Trajectory) UsageReport() (UsageReport, error) {
	if err := t.CheckCoverage(); err != nil {
		return UsageReport{}, err
	}
	var report UsageReport
	for _, entry := range t.calls.usage {
		report.Entries = append(report.Entries, UsageEntry{EffectID: entry.EffectID, Receipt: entry.Receipt.Clone()})
	}
	slices.SortFunc(report.Entries, func(left, right UsageEntry) int {
		if order := left.EffectID.Compare(right.EffectID); order != 0 {
			return order
		}
		return cmp.Compare(left.Receipt.ID, right.Receipt.ID)
	})
	for _, entry := range report.Entries {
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

func (c *callProjection) addUsage(entry UsageEntry) error {
	id := entry.Receipt.ID
	if previous, found := c.usage[id]; found {
		if !reflect.DeepEqual(previous.Receipt, entry.Receipt) {
			return fmt.Errorf("%w: conflicting evidence for one usage receipt", ErrInvalidTrajectory)
		}
		return nil
	}
	c.usage[id] = entry
	return nil
}

// An investigated settlement can resolve uncertainty without adding token
// counts. Keep any usage already observed for this exact model effect.
func (c *callProjection) recordGeneration(effect run.EffectID, settlement interaction.ModelSettlement) error {
	entry := generationUsage(effect, settlement.Response)
	id := entry.Receipt.ID
	prior, found := c.usage[id]
	if found && (prior.EffectID != effect || prior.Receipt.Source != metering.Generation) {
		return fmt.Errorf("%w: usage receipt %q already belongs to another call", ErrInvalidTrajectory, id)
	}
	if entry.Receipt.Tokens == nil && prior.Receipt.Tokens != nil {
		return nil
	}
	if settlement.Outcome == interaction.ModelOutcomeNotExecuted {
		delete(c.usage, id)
		return nil
	}
	c.usage[id] = entry
	return nil
}

func generationUsage(effect run.EffectID, response *chat.Response) UsageEntry {
	r := metering.Receipt{ID: "generation:" + effect.String(), Source: metering.Generation}
	if response != nil && response.Metadata != nil {
		r.Model = response.Metadata.Model
		r.Tokens = response.Metadata.Usage
	}
	return UsageEntry{EffectID: effect, Receipt: r.Clone()}
}
