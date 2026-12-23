package run

import "time"

type PendingEffect struct {
	Request EffectRequest
	Outcome Settlement
}

type ProcessInspection struct {
	ID      ProcessID
	Program ProgramRef
	Status  Status
	// Paused reports a pause of this process itself, the one [Handle.Resume] ends
	// here. Status is StatusPaused under a paused ancestor as well.
	Paused      bool
	Termination Termination
	Usage       Usage
	StartedAt   time.Time
	FinishedAt  time.Time
	Waits       []Wait
	// WakeAt is when a waiting process continues without a message, if it does.
	WakeAt time.Time
	// RequestedTermination is what a process still cleaning up will end with
	// unless it reaches an outcome of its own. Termination is set only on exit.
	RequestedTermination Termination
	PendingEffects       []PendingEffect
	// ReapedEffects holds the Effects that reaped descendants exited with
	// Unknown. An exited process keeps its own in PendingEffects.
	ReapedEffects []PendingEffect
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
