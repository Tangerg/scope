package trajectory

import (
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/run"
)

// Coverage declares the protocol each Program speaks. Every dispatcher Effect
// of a process that runs an Interactions Program is decoded as a model or tool
// call; the Effects of an Opaque Program are never interpreted. The Program
// that emits an Effect owns its protocol, so the declaration names Programs
// rather than Effects and cannot disagree with a payload.
type Coverage struct {
	Interactions []run.ProgramRef `json:"interactions,omitempty"`
	Opaque       []run.ProgramRef `json:"opaque,omitempty"`
}

func (c *Coverage) clone() *Coverage {
	if c == nil {
		return nil
	}
	return &Coverage{Interactions: slices.Clone(c.Interactions), Opaque: slices.Clone(c.Opaque)}
}

func (c Coverage) Validate() error {
	_, err := c.programs()
	return err
}

func (c Coverage) programs() (map[run.ProgramRef]bool, error) {
	declared := make(map[run.ProgramRef]bool, len(c.Interactions)+len(c.Opaque))
	for _, program := range slices.Concat(c.Interactions, c.Opaque) {
		if !program.Valid() || declared[program] {
			return nil, fmt.Errorf("%w: coverage requires unique valid Program references", ErrInvalidTrajectory)
		}
		declared[program] = true
	}
	return declared, nil
}

func (c Coverage) undeclaredEffect(log run.Log) (run.EffectID, error) {
	declared, err := c.programs()
	if err != nil {
		return run.EffectID{}, err
	}
	covered := make(map[run.ProcessID]bool)
	for _, entry := range log.Entries {
		if start, ok := entry.Start(); ok {
			covered[start.Process] = declared[start.Program]
			continue
		}
		step, ok := entry.Record.(run.Stepped)
		if !ok || covered[step.Process] {
			continue
		}
		for intent := range step.Intents() {
			if intent.Effect.Target() == run.EffectTargetDispatcher {
				return intent.ID, nil
			}
		}
	}
	return run.EffectID{}, nil
}
