package qdrant

import (
	"strings"
	"testing"

	sdkqdrant "github.com/qdrant/go-client/qdrant"
)

// Qdrant acknowledges an update once it is in the write-ahead log, unless the
// request waits.
func TestWriteRequestsWaitForApplication(t *testing.T) {
	t.Parallel()

	store := &Store{collectionName: "documents"}
	t.Run("delete by filter", func(t *testing.T) {
		request := store.buildDeletePoints(sdkqdrant.NewPointsSelectorFilter(&sdkqdrant.Filter{}))
		assertWaits(t, request.Wait)
	})
	t.Run("delete by id", func(t *testing.T) {
		request := store.buildDeletePoints(sdkqdrant.NewPointsSelector(sdkqdrant.NewIDNum(1)))
		assertWaits(t, request.Wait)
	})

}

func TestWriteRequiresTheUpdateToBeApplied(t *testing.T) {
	t.Parallel()

	accepted := map[sdkqdrant.UpdateStatus]bool{
		sdkqdrant.UpdateStatus_Completed:           true,
		sdkqdrant.UpdateStatus_Acknowledged:        false,
		sdkqdrant.UpdateStatus_WaitTimeout:         false,
		sdkqdrant.UpdateStatus_ClockRejected:       false,
		sdkqdrant.UpdateStatus_UnknownUpdateStatus: false,
	}

	for status, want := range accepted {
		t.Run(status.String(), func(t *testing.T) {
			t.Parallel()

			err := requireAppliedUpdate(&sdkqdrant.UpdateResult{Status: status}, "upsert")
			if want {
				if err != nil {
					t.Fatalf("requireAppliedUpdate(%s) = %v, want nil", status, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("requireAppliedUpdate(%s) = nil, want the unapplied write reported", status)
			}
			if !strings.Contains(err.Error(), status.String()) {
				t.Fatalf("requireAppliedUpdate(%s) = %v, want an error naming the status", status, err)
			}
		})
	}

	if err := requireAppliedUpdate(nil, "upsert"); err == nil {
		t.Fatal("requireAppliedUpdate(nil) = nil, want the absent result reported")
	}
}

func assertWaits(t *testing.T, wait *bool) {
	t.Helper()
	if wait == nil {
		t.Fatal("write request does not ask Qdrant to wait for application")
	}
	if !*wait {
		t.Fatal("write request explicitly declines to wait for application")
	}
}
