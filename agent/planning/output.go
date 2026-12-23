package planning

import (
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/internal/enum"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

// Outcome is the reason Planning completed.
type Outcome string

const (
	OutcomeInvalid Outcome = ""
	// OutcomeAchieved means that the last observed WorldState satisfies the
	// Goal.
	OutcomeAchieved Outcome = "achieved"
	// OutcomeUnreachable means that the first search found no plan.
	OutcomeUnreachable Outcome = "unreachable"
	// OutcomeStuck means that a search after an attempt found no plan.
	OutcomeStuck Outcome = "stuck"
	// OutcomeExhausted means that MaxActionAttempts allowed no further attempt.
	OutcomeExhausted Outcome = "exhausted"
)

func (Outcome) JSONSchemaEnum() []string {
	return []string{string(OutcomeAchieved), string(OutcomeUnreachable), string(OutcomeStuck), string(OutcomeExhausted)}
}

func (o Outcome) Valid() bool { return slices.Contains(o.JSONSchemaEnum(), string(o)) }

func (o Outcome) String() string { return enum.String(o) }

// AttemptStatus is the result of one attempt at an Action.
type AttemptStatus string

const (
	AttemptInvalid AttemptStatus = ""
	// AttemptSucceeded means that every predicted effect was observed.
	AttemptSucceeded AttemptStatus = "succeeded"
	// AttemptFailed means that the child did not complete.
	AttemptFailed AttemptStatus = "failed"
	// AttemptUnconfirmed means that the child completed but not every predicted
	// effect was observed.
	AttemptUnconfirmed AttemptStatus = "unconfirmed"
)

func (AttemptStatus) JSONSchemaEnum() []string {
	return []string{string(AttemptSucceeded), string(AttemptFailed), string(AttemptUnconfirmed)}
}

func (a AttemptStatus) Valid() bool { return slices.Contains(a.JSONSchemaEnum(), string(a)) }

func (a AttemptStatus) String() string { return enum.String(a) }

// Attempt is one attempt at an Action. Only a failed one has a Diagnostic.
type Attempt struct {
	ActionName run.QualifiedName `json:"action_name"`
	Status     AttemptStatus     `json:"status"`
	Diagnostic string            `json:"diagnostic,omitempty"`
}

func (a Attempt) Validate() error {
	if !a.ActionName.Valid() || !a.Status.Valid() {
		return fmt.Errorf("%w: invalid Action attempt identity or status", ErrInvalidOutput)
	}
	if a.Status != AttemptFailed {
		if a.Diagnostic != "" {
			return fmt.Errorf("%w: only a failed Action attempt has a diagnostic", ErrInvalidOutput)
		}
		return nil
	}
	if !run.ValidDiagnostic(a.Diagnostic) {
		return fmt.Errorf("%w: failed Action attempt requires a bounded diagnostic", ErrInvalidOutput)
	}
	return nil
}

// Output is the result of Planning. WorldState is the last observation, and
// Attempts are in the order they were made.
type Output struct {
	Outcome    Outcome    `json:"outcome"`
	WorldState WorldState `json:"world_state"`
	Attempts   []Attempt  `json:"attempts"`
}

// PlanningPasses returns the number of searches the Planner made.
func (o Output) PlanningPasses() uint64 {
	passes := uint64(len(o.Attempts))
	if o.Outcome == OutcomeUnreachable || o.Outcome == OutcomeStuck {
		passes++
	}
	return passes
}

// Validate checks Attempts and that they are consistent with Outcome. It cannot
// check them against the Goal and the Actions.
func (o Output) Validate() error {
	if !o.Outcome.Valid() {
		return fmt.Errorf("%w: unknown Outcome", ErrInvalidOutput)
	}
	if err := validateAttempts(o.Attempts); err != nil {
		return err
	}
	switch o.Outcome {
	case OutcomeUnreachable:
		if len(o.Attempts) != 0 {
			return fmt.Errorf("%w: an unreachable Goal has no attempted Actions", ErrInvalidOutput)
		}
	case OutcomeStuck, OutcomeExhausted:
		if len(o.Attempts) == 0 {
			return fmt.Errorf("%w: Outcome %q requires attempted Actions", ErrInvalidOutput, o.Outcome)
		}
	}
	return nil
}

func validateAttempts(attempts []Attempt) error {
	for index, attempt := range attempts {
		if err := attempt.Validate(); err != nil {
			return fmt.Errorf("attempt %d: %w", index, err)
		}
	}
	return nil
}

// JSON Schema counts characters. Validate enforces the limit in UTF-8 bytes.
func (Attempt) JSONSchemaConstraints() jsonschema.Constraints {
	return jsonschema.Constraints{Properties: map[string]jsonschema.Constraints{"diagnostic": {MinLength: new(uint64(1)), MaxLength: new(uint64(run.MaxDiagnosticBytes))}}}
}
