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
	// Paused reports whether the process itself is paused; [Handle.Resume] ends
	// that. Status is StatusPaused below a paused ancestor too.
	Paused      bool
	Termination Termination
	Usage       Usage
	StartedAt   time.Time
	FinishedAt  time.Time
	Waits       []Wait
	// WakeAt is when a waiting process continues without a message, or zero.
	WakeAt time.Time
	// RequestedTermination is what a process that is cleaning up will end with,
	// unless it reaches an outcome of its own. Termination is set only once the
	// process has exited.
	RequestedTermination Termination
	PendingEffects       []PendingEffect
	// ReapedEffects are the Effects that descendants no longer in the tree
	// exited with Unknown.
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
