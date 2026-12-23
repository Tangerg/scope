package trajectory

import (
	"fmt"
	"math"

	"github.com/Tangerg/scope/agent/interaction"
)

type UsageReport struct {
	Entries     []interaction.UsageEntry
	KnownTokens int64
	Missing     int
}

func newUsageReport(entries []interaction.UsageEntry) (UsageReport, error) {
	report := UsageReport{Entries: entries}
	for _, entry := range entries {
		tokens, complete := entry.Receipt.Counts.Total()
		if !complete {
			report.Missing++
		}
		if tokens > math.MaxInt64-report.KnownTokens {
			return UsageReport{}, fmt.Errorf("%w: total model tokens overflow int64", ErrInvalidTrajectory)
		}
		report.KnownTokens += tokens
	}
	return report, nil
}
