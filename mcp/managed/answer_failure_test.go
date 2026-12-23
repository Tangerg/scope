package managed

import (
	"context"
	"errors"
	"testing"

	"github.com/Tangerg/scope/agent/run"
)

func TestAnswerFailureRejectsOnlyContractContradictions(t *testing.T) {
	for _, unacknowledged := range []error{errors.New("connection refused"), run.ErrProcessNotActive} {
		if err := answerFailure(unacknowledged); !errors.Is(err, errUnavailable) {
			t.Fatalf("%v = %v, want unavailable", unacknowledged, err)
		}
	}
	for _, expired := range []error{run.ErrWaitNotPending, run.ErrProcessFinished} {
		if err := answerFailure(expired); !errors.Is(err, errContinuation) {
			t.Fatalf("%v = %v, want invalid continuation", expired, err)
		}
	}
	for _, contradiction := range []error{run.ErrSignalConflict, run.ErrSignalRejected, run.ErrInvalidPayload} {
		if err := answerFailure(contradiction); !errors.Is(err, errArguments) {
			t.Fatalf("%v = %v, want invalid arguments", contradiction, err)
		}
	}
	if err := answerFailure(context.Canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation = %v", err)
	}
}
