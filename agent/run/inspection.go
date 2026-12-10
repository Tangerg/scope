package run

import "time"

type PendingEffect struct {
	Request EffectRequest
	Outcome Settlement
	Failure *Failure
}

type ProcessInspection struct {
	ID             ProcessID
	Program        ProgramRef
	Status         Status
	Termination    Termination
	Usage          Usage
	StartedAt      time.Time
	FinishedAt     time.Time
	Waits          []Wait
	PendingEffects []PendingEffect
	// ReapedUnknown holds the Effects that reaped descendants exited with
	// Unknown. An exited process keeps its own in PendingEffects.
	ReapedUnknown []PendingEffect
}

type TreeInspection struct {
	Root      ProcessID
	Head      LSN
	Epoch     Epoch
	Processes []ProcessInspection
}

func (t TreeInspection) Process(id ProcessID) (ProcessInspection, bool) {
	for _, p := range t.Processes {
		if p.ID == id {
			return p, true
		}
	}
	return ProcessInspection{}, false
}
