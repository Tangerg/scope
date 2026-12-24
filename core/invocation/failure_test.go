package invocation_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/Tangerg/scope/core/invocation"
)

func TestFailureScopesExecutionEvidenceWithoutHidingCauses(t *testing.T) {
	cause := errors.New("request blocked")
	inner := &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: cause}
	failed := &invocation.Failure{Kind: invocation.FailureFailed, Cause: fmt.Errorf("continuation: %w", inner)}
	unknown := &invocation.Failure{Kind: invocation.FailureUnknown, Cause: inner}
	for _, test := range []struct {
		name string
		err  error
		want invocation.FailureKind
	}{
		{name: "absent", want: invocation.FailureNone},
		{name: "ordinary", err: cause, want: invocation.FailureUnknown},
		{name: "not executed", err: inner, want: invocation.FailureNotExecuted},
		{name: "transparent wrapping", err: fmt.Errorf("adapter: %w", inner), want: invocation.FailureNotExecuted},
		{name: "single joined boundary", err: errors.Join(inner), want: invocation.FailureNotExecuted},
		{name: "completed earlier work", err: failed, want: invocation.FailureFailed},
		{name: "unknown current work", err: unknown, want: invocation.FailureUnknown},
		{name: "unowned joined cause", err: errors.Join(inner, cause), want: invocation.FailureUnknown},
		{name: "unowned joined empty wrapper", err: errors.Join(inner, emptyFailureJoin{}), want: invocation.FailureUnknown},
		{name: "competing boundaries", err: errors.Join(inner, failed), want: invocation.FailureUnknown},
		{name: "independent matching boundaries", err: errors.Join(inner, inner), want: invocation.FailureUnknown},
		{name: "owned joined diagnostics", err: &invocation.Failure{Kind: invocation.FailureFailed, Cause: errors.Join(inner, cause)}, want: invocation.FailureFailed},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := invocation.ClassifyFailure(test.err); got != test.want {
				t.Fatalf("classification=%s want=%s error=%v", got, test.want, test.err)
			}
			if test.err != nil && !errors.Is(test.err, cause) {
				t.Fatal("execution scope hid the diagnostic cause")
			}
		})
	}
	if boundary, ok := errors.AsType[*invocation.Failure](failed); !ok || boundary != failed || !errors.Is(failed, inner) {
		t.Fatal("diagnostic inspection lost the composed failure chain")
	}
}

type emptyFailureJoin struct{}

func (emptyFailureJoin) Error() string   { return "unowned diagnostic" }
func (emptyFailureJoin) Unwrap() []error { return nil }

type nilFailureCause struct{}

func (*nilFailureCause) Error() string { panic("typed nil cause must not be called") }

func TestInvalidFailureNeverEstablishesExecutionEvidence(t *testing.T) {
	var nilBoundary *invocation.Failure
	var nilCause *nilFailureCause
	for _, failure := range []*invocation.Failure{
		nilBoundary,
		{},
		{Kind: "unsupported", Cause: errors.New("cause")},
		{Kind: invocation.FailureNotExecuted},
		{Kind: invocation.FailureFailed, Cause: nilCause},
	} {
		if !errors.Is(failure.Validate(), invocation.ErrInvalidFailure) || invocation.ClassifyFailure(failure) != invocation.FailureUnknown {
			t.Fatalf("invalid boundary established a result: %#v", failure)
		}
		if failure.Error() != invocation.ErrInvalidFailure.Error() {
			t.Fatal("invalid boundary diagnostic changed")
		}
	}
	if got := invocation.ClassifyFailure(fmt.Errorf("wrapper: %w", nilCause)); got != invocation.FailureUnknown {
		t.Fatalf("wrapped typed nil=%s", got)
	}
	if nilBoundary.Unwrap() != nil || (&invocation.Failure{Kind: invocation.FailureFailed, Cause: nilCause}).Unwrap() != nil {
		t.Fatal("invalid nil cause escaped the failure boundary")
	}
}

func TestEvidenceDecidesWhatAFailedStepMeansForTheCall(t *testing.T) {
	cause := errors.New("step failed")
	refused := &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: cause}
	notExecuted := fmt.Errorf("request: %w", refused)
	failed := fmt.Errorf("request: %w", &invocation.Failure{Kind: invocation.FailureFailed, Cause: refused})
	unknown := errors.Join(refused, cause)
	for _, test := range []struct {
		evidence invocation.Evidence
		want     map[error]invocation.FailureKind
	}{
		{invocation.NoEvidence, map[error]invocation.FailureKind{
			notExecuted: invocation.FailureNotExecuted, failed: invocation.FailureFailed, unknown: invocation.FailureUnknown, cause: invocation.FailureUnknown,
		}},
		{invocation.PrerequisiteFailed, map[error]invocation.FailureKind{
			notExecuted: invocation.FailureNotExecuted, failed: invocation.FailureFailed, unknown: invocation.FailureFailed, cause: invocation.FailureFailed,
		}},
		{invocation.PrerequisiteCompleted, map[error]invocation.FailureKind{
			notExecuted: invocation.FailureFailed, failed: invocation.FailureFailed, unknown: invocation.FailureUnknown, cause: invocation.FailureUnknown,
		}},
		{invocation.OutputObserved, map[error]invocation.FailureKind{
			notExecuted: invocation.FailureUnknown, failed: invocation.FailureFailed, unknown: invocation.FailureUnknown, cause: invocation.FailureUnknown,
		}},
	} {
		for err, want := range test.want {
			got := test.evidence.Reconcile(err)
			if invocation.ClassifyFailure(got) != want || !errors.Is(got, cause) {
				t.Errorf("evidence %d turned %v into %v, want %s", test.evidence, err, got, want)
			}
			if want == invocation.ClassifyFailure(err) && !errors.Is(err, got) {
				t.Errorf("evidence %d wrapped %v again: %v", test.evidence, err, got)
			}
		}
		if err := test.evidence.Reconcile(nil); err != nil {
			t.Errorf("evidence %d made an error of success: %v", test.evidence, err)
		}
	}
}

type exchange struct {
	sent, answered bool
	cause          error
}

func (e exchange) Error() string  { return "exchange: " + e.cause.Error() }
func (e exchange) Unwrap() error  { return e.cause }
func (e exchange) Sent() bool     { return e.sent }
func (e exchange) Answered() bool { return e.answered }

func TestFailureOfReadsOnlyTheOutermostExchange(t *testing.T) {
	cause := errors.New("connection reset")
	unsent, lost, refused := exchange{cause: cause}, exchange{sent: true, cause: cause}, exchange{sent: true, answered: true, cause: cause}
	for _, test := range []struct {
		name string
		err  error
		want invocation.FailureKind
	}{
		{name: "nothing about an exchange", err: cause, want: invocation.FailureUnknown},
		{name: "nothing sent", err: unsent, want: invocation.FailureNotExecuted},
		{name: "no answer", err: lost, want: invocation.FailureUnknown},
		{name: "refusal", err: refused, want: invocation.FailureFailed},
		{name: "wrapped refusal", err: fmt.Errorf("adapter: %w", refused), want: invocation.FailureFailed},
		{name: "refusal of an earlier exchange", err: exchange{sent: true, cause: refused}, want: invocation.FailureUnknown},
		{name: "nothing sent because of another exchange", err: exchange{cause: refused}, want: invocation.FailureNotExecuted},
		{name: "claim of a nested call", err: exchange{sent: true, cause: &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: cause}}, want: invocation.FailureUnknown},
		{name: "two exchanges", err: errors.Join(unsent, refused), want: invocation.FailureUnknown},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := invocation.FailureOf(test.err)
			if invocation.ClassifyFailure(err) != test.want || !errors.Is(err, cause) {
				t.Fatalf("FailureOf() = %v, want %s", err, test.want)
			}
		})
	}
	if err := invocation.FailureOf(nil); err != nil {
		t.Fatalf("FailureOf(nil) = %v", err)
	}
}
