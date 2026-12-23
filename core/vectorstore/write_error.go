package vectorstore

import (
	"errors"
	"fmt"
	"slices"
)

var ErrInvalidWriteOutcome = errors.New("vectorstore: invalid write outcome")

// WriteOutcome sorts the IDs of a failed write by what the backend
// acknowledged. Each ID appears in one field.
type WriteOutcome struct {
	// Acknowledged holds the IDs whose whole write group the backend confirmed.
	Acknowledged []string
	// Rejected holds the IDs that the backend refused.
	Rejected []string
	// Unconfirmed holds the IDs that were sent and whose outcome is unknown.
	Unconfirmed []string
	// AcknowledgedCount is how many of Unconfirmed the backend confirmed, when
	// it reported a number without IDs.
	AcknowledgedCount *int
	// Unattempted holds the IDs that were never sent.
	Unattempted []string
}

func (w WriteOutcome) Clone() WriteOutcome {
	w.Acknowledged = slices.Clone(w.Acknowledged)
	w.Rejected = slices.Clone(w.Rejected)
	w.Unconfirmed = slices.Clone(w.Unconfirmed)
	w.Unattempted = slices.Clone(w.Unattempted)
	if w.AcknowledgedCount != nil {
		w.AcknowledgedCount = new(*w.AcknowledgedCount)
	}
	return w
}

// WriteError reports how far a write got before it failed. A confirmed record
// may not be visible to a search yet. An unconfirmed one may have been written,
// so the error alone is no reason to send it again.
type WriteError struct {
	outcome WriteOutcome
	err     error
}

// NewWriteError joins cause with ErrInvalidWriteOutcome when outcome
// contradicts itself.
func NewWriteError(cause error, outcome WriteOutcome) error {
	failure := &WriteError{outcome: outcome.Clone(), err: cause}
	if err := failure.validate(); err != nil {
		return errors.Join(cause, err)
	}
	return failure
}

func (w *WriteError) validate() error {
	seen := make(map[string]bool)
	for _, partition := range [][]string{w.outcome.Acknowledged, w.outcome.Rejected, w.outcome.Unconfirmed, w.outcome.Unattempted} {
		for _, id := range partition {
			if seen[id] {
				return fmt.Errorf("%w: duplicate ID %q", ErrInvalidWriteOutcome, id)
			}
			seen[id] = true
		}
	}
	if count := w.outcome.AcknowledgedCount; count != nil && (*count < 0 || *count > len(w.outcome.Unconfirmed)) {
		return fmt.Errorf("%w: aggregate acknowledgment %d outside [0, %d]", ErrInvalidWriteOutcome, *count, len(w.outcome.Unconfirmed))
	}
	return nil
}

// Outcome returns a copy.
func (w *WriteError) Outcome() WriteOutcome { return w.outcome.Clone() }

func (w *WriteError) Error() string {
	return fmt.Sprintf("vectorstore: write: %v (acknowledged=%d, rejected=%d, unconfirmed=%d, unattempted=%d)",
		w.err, len(w.outcome.Acknowledged), len(w.outcome.Rejected), len(w.outcome.Unconfirmed), len(w.outcome.Unattempted))
}

func (w *WriteError) Unwrap() error { return w.err }
