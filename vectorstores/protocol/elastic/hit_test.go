package elastic

import (
	"encoding/json"
	"testing"
)

func TestHitOwnsIdentitySourceRoutingAndConcurrencyAdmission(t *testing.T) {
	valid := Hit{Index: "documents", ID: "one", SeqNo: new(int64(0)), PrimaryTerm: new(int64(1)), Source: json.RawMessage(`{}`)}
	if err := valid.validate(); err != nil {
		t.Fatal(err)
	}
	held, err := valid.version()
	if err != nil || held.seqNo != 0 || held.primaryTerm != 1 {
		t.Fatalf("version=%+v error=%v", held, err)
	}
	for _, change := range []func(*Hit){
		func(h *Hit) { h.Index = "" },
		func(h *Hit) { h.ID = "" },
		func(h *Hit) { h.Routing = "tenant" },
		func(h *Hit) { h.Fields = map[string][]json.RawMessage{"_routing": {json.RawMessage(`"tenant"`)}} },
		func(h *Hit) { h.Source = nil },
	} {
		hit := valid
		change(&hit)
		if err := hit.validate(); err == nil {
			t.Fatalf("invalid hit accepted: %+v", hit)
		}
	}
	for _, change := range []func(*Hit){
		func(h *Hit) { h.SeqNo = nil },
		func(h *Hit) { h.PrimaryTerm = nil },
		func(h *Hit) { h.SeqNo = new(int64(-1)) },
		func(h *Hit) { h.PrimaryTerm = new(int64(0)) },
	} {
		hit := valid
		change(&hit)
		if _, err := hit.version(); err == nil {
			t.Fatalf("invalid version accepted: %+v", hit)
		}
	}
}
