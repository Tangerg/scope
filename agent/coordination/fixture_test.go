package coordination

import (
	"context"
	jsonv2 "encoding/json/v2"
	"testing"
	"time"

	"github.com/Tangerg/scope/agent/run"
)

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func turn(step uint64, messages ...run.Message) run.Turn {
	return run.Turn{Process: must(run.ParseProcessID("coordination-test")), Step: step, At: time.Unix(int64(step), 0).UTC(), Inbox: must(run.NewInbox(messages...))}
}

func settled(value any) run.Settlement {
	return must(run.NewSettlement(run.SettlementStatusSucceeded, must(run.EncodePayload(value))))
}

func ended(value any) run.Termination {
	wire := must(jsonv2.Marshal(struct {
		Output run.Payload `json:"output"`
	}{must(run.EncodePayload(value))}))
	var result run.Termination
	if err := jsonv2.Unmarshal(wire, &result); err != nil {
		panic(err)
	}
	return result
}

func waitFor(t *testing.T, runtime *run.Runtime, id run.ProcessID) run.Wait {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for view, err := range runtime.Watch(ctx, id.Root()) {
		if err != nil {
			t.Fatal(err)
		}
		process, _ := view.Process(id)
		if len(process.Waits) == 1 {
			return process.Waits[0]
		}
	}
	t.Fatal("tree exited before publishing the expected wait")
	return run.Wait{}
}
