package managed

import (
	"context"
	"errors"
	"fmt"
	"testing"

	sdka2a "github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/Tangerg/scope/agent/run"
)

func TestAnswerFailureRejectsOnlyContractContradictions(t *testing.T) {
	for _, unacknowledged := range []error{fmt.Errorf("load tree: %w", errors.New("connection refused")), run.ErrProcessNotActive} {
		if err := answerFailure(unacknowledged); !errors.Is(err, sdka2a.ErrInternalError) {
			t.Fatalf("%v = %v, want internal error", unacknowledged, err)
		}
	}
	for _, contradiction := range []error{run.ErrSignalConflict, run.ErrSignalRejected, run.ErrWaitNotPending, run.ErrInvalidPayload, run.ErrProcessNotFound} {
		if err := answerFailure(contradiction); !errors.Is(err, sdka2a.ErrInvalidRequest) {
			t.Fatalf("%v = %v, want invalid request", contradiction, err)
		}
	}
	if err := answerFailure(run.ErrTreeNotFound); !errors.Is(err, sdka2a.ErrTaskNotFound) {
		t.Fatalf("missing tree = %v, want task not found", err)
	}
	if err := answerFailure(run.ErrProcessFinished); !errors.Is(err, sdka2a.ErrUnsupportedOperation) {
		t.Fatalf("finished = %v, want unsupported operation", err)
	}
	if err := answerFailure(context.DeadlineExceeded); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline = %v", err)
	}
}
