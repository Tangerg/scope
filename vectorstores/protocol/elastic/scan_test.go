package elastic

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

func scrollPage(cursor string, total int, hits ...string) string {
	return fmt.Sprintf(`{"_scroll_id":%q,"timed_out":false,"_shards":{"total":1,"successful":1,"failed":0},"hits":{"total":{"value":%d,"relation":"eq"},"hits":[%s]}}`, cursor, total, strings.Join(hits, ","))
}

func scrollHit(id, tenant string) string {
	return fmt.Sprintf(`{"_index":"documents","_id":%q,"_seq_no":3,"_primary_term":1,"_source":{"metadata_json":%q}}`, id, `{"tenant":"`+tenant+`"}`)
}

func selectFixture(t *testing.T, store *Store, budget vectorstore.ScanBudget, predicate filter.Predicate) (map[string]version, error) {
	t.Helper()
	meter, err := budget.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = meter.End(nil) }()
	return store.selectMatches(meter, predicate)
}

func everyRecord() filter.Predicate { return filter.IsNull("absent") }

func TestScrollExhaustsMembershipBeforeReturningAndClearsLatestCursor(t *testing.T) {
	transport := &scriptedTransport{t: t, replies: []wireReply{
		{status: 200, body: scrollPage("first", 2, scrollHit("one", "alpha"))},
		{status: 200, body: scrollPage("last", 2, scrollHit("two", "beta"))},
		{status: 200, body: `{"succeeded":true,"num_freed":1}`},
	}}
	selected, err := selectFixture(t, protocolStore(transport, 0), fixtureBudget(), filter.EQ("tenant", "alpha"))
	if err != nil || len(selected) != 1 || selected["one"] != (version{seqNo: 3, primaryTerm: 1}) {
		t.Fatalf("selection=%v error=%v", selected, err)
	}
	if want := `{"size":1000,"track_total_hits":true,"stored_fields":["_routing"],"_source":["metadata_json"],"seq_no_primary_term":true,"sort":["_doc"]}`; transport.requests[0].body != want {
		t.Fatalf("scan asked for %s, want only what a predicate reads: %s", transport.requests[0].body, want)
	}
	var paths []string
	for _, request := range transport.requests {
		paths = append(paths, request.path)
	}
	if !slices.Equal(paths, []string{"/documents/_search", "/_search/scroll", "/_search/scroll"}) {
		t.Fatalf("paths=%v", paths)
	}
	cleanup := transport.requests[len(transport.requests)-1]
	if cleanup.method != http.MethodDelete || cleanup.body != `{"scroll_id":["last"]}` {
		t.Fatalf("cleanup=%+v", cleanup)
	}
	for _, body := range transport.bodies {
		if !body.closed {
			t.Fatal("response body leaked")
		}
	}
}

func TestScrollRejectsUntrustworthyPagesAndStillCleansUp(t *testing.T) {
	first := scrollPage("first", 1, scrollHit("one", "alpha"))
	for _, sample := range []struct {
		name   string
		pages  []string
		budget bool
	}{
		{name: "missing shard acknowledgment", pages: []string{strings.Replace(first, `"_shards"`, `"unrecognized_shards"`, 1)}},
		{name: "timeout", pages: []string{strings.Replace(first, `"timed_out":false`, `"timed_out":true`, 1)}},
		{name: "early termination", pages: []string{strings.Replace(first, `"timed_out":false`, `"timed_out":false,"terminated_early":true`, 1)}},
		{name: "inexact total", pages: []string{strings.Replace(first, `"relation":"eq"`, `"relation":"gte"`, 1)}},
		{name: "foreign index", pages: []string{strings.Replace(first, `"_index":"documents"`, `"_index":"other"`, 1)}},
		{name: "record budget", pages: []string{scrollPage("first", 11)}, budget: true},
		{name: "unprojected source", pages: []string{strings.Replace(first, `"_source":{`, `"_source":{"content":"text",`, 1)}},
		{name: "missing version", pages: []string{strings.Replace(first, `"_seq_no":3,`, ``, 1)}},
		{name: "missing metadata", pages: []string{strings.Replace(first, `"metadata_json"`, `"content"`, 1)}},
		{name: "more records than declared", pages: []string{scrollPage("first", 1, scrollHit("one", "alpha"), scrollHit("two", "alpha"))}},
		{name: "fewer records than declared", pages: []string{scrollPage("first", 2, scrollHit("one", "alpha")), scrollPage("second", 2)}},
		{name: "truncated after cursor", pages: []string{`{"_scroll_id":"observed","hits":`}},
	} {
		t.Run(sample.name, func(t *testing.T) {
			transport := &scriptedTransport{t: t}
			for _, page := range sample.pages {
				transport.replies = append(transport.replies, wireReply{status: 200, body: page})
			}
			transport.replies = append(transport.replies, wireReply{status: 200, body: `{"succeeded":true,"num_freed":1}`})
			selected, err := selectFixture(t, protocolStore(transport, 0), fixtureBudget(), everyRecord())
			if err == nil || selected != nil {
				t.Fatalf("selection=%v error=%v", selected, err)
			}
			if sample.budget && !errors.Is(err, vectorstore.ErrScanBudget) {
				t.Fatal(err)
			}
			last := transport.requests[len(transport.requests)-1]
			if last.method != http.MethodDelete {
				t.Fatalf("cursor leaked: %+v", transport.requests)
			}
		})
	}
}

func TestScrollResponseBudgetPreservesCleanupCause(t *testing.T) {
	cause := errors.New("cleanup failed")
	oversized := `{"_scroll_id":"latest","padding":"` + strings.Repeat("x", 1024) + `"}`
	for _, later := range []bool{false, true} {
		for _, nativeLimit := range []bool{false, true} {
			t.Run(fmt.Sprintf("later=%t/native=%t", later, nativeLimit), func(t *testing.T) {
				limit := int64(64)
				var replies []wireReply
				if later {
					first := scrollPage("previous", 2, scrollHit("one", "alpha"))
					replies = append(replies, wireReply{status: 200, body: first})
					limit += int64(len(first))
				}
				replies = append(replies, wireReply{status: 200, body: oversized}, wireReply{status: 503, body: `{}`, closeErr: cause})
				transport := &scriptedTransport{t: t, replies: replies}
				store, budget := protocolStore(transport, 0), fixtureBudget()
				if nativeLimit {
					store = protocolStore(transport, limit)
				} else {
					budget.MaxBytes = limit
				}
				selected, err := selectFixture(t, store, budget, everyRecord())
				if selected != nil || !errors.Is(err, cause) {
					t.Fatalf("selection=%v error=%v", selected, err)
				}
				_, limited := errors.AsType[*http.MaxBytesError](err)
				if limited != nativeLimit || errors.Is(err, vectorstore.ErrScanBudget) == nativeLimit {
					t.Fatal(err)
				}
				if cleanup := transport.requests[len(transport.requests)-1]; cleanup.body != `{"scroll_id":["latest"]}` {
					t.Fatalf("cleanup=%+v; the latest observed cursor was lost", cleanup)
				}
			})
		}
	}
}

func TestScrollCleanupMustAcknowledgeRelease(t *testing.T) {
	for _, receipt := range []string{`{`, `{}`, `{"succeeded":false,"num_freed":1}`, `{"succeeded":true,"num_freed":-1}`} {
		t.Run(receipt, func(t *testing.T) {
			transport := &scriptedTransport{t: t, replies: []wireReply{{status: 200, body: scrollPage("first", 0)}, {status: 200, body: receipt}}}
			selected, err := selectFixture(t, protocolStore(transport, 0), fixtureBudget(), everyRecord())
			if selected != nil || err == nil {
				t.Fatalf("selection=%v error=%v", selected, err)
			}
		})
	}
}

func TestCanceledScanClearsItsScroll(t *testing.T) {
	transport := &scriptedTransport{t: t, replies: []wireReply{
		{status: 200, body: scrollPage("first", 2, scrollHit("one", "alpha"))},
		{status: 200, body: `{"succeeded":true,"num_freed":1}`},
	}}
	store := protocolStore(transport, 0)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	store.client.perform = func(request *http.Request) (*http.Response, error) {
		defer cancel()
		return transport.perform(request)
	}
	err := store.DeleteMatching(ctx, everyRecord(), fixtureBudget())
	last := transport.requests[len(transport.requests)-1]
	if !errors.Is(err, context.Canceled) || last.method != http.MethodDelete || last.body != `{"scroll_id":["first"]}` {
		t.Fatalf("error = %v, last request = %+v; want the scroll deleted after the cancellation", err, last)
	}
}

func TestScanPageFitsTheResultWindow(t *testing.T) {
	transport := &scriptedTransport{t: t, replies: []wireReply{{status: 200, body: scrollPage("first", 0)}, {status: 200, body: `{"succeeded":true,"num_freed":1}`}}}
	store := protocolStore(transport, 0)
	store.index.resultWindow = 7
	if _, err := selectFixture(t, store, fixtureBudget(), everyRecord()); err != nil || !strings.HasPrefix(transport.requests[0].body, `{"size":7,`) {
		t.Fatalf("error = %v, request %s", err, transport.requests[0].body)
	}
}

func TestElapsedGrantIsTheScanBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := protocolStore(&scriptedTransport{t: t}, 0)
		store.client.perform = func(request *http.Request) (*http.Response, error) {
			<-request.Context().Done()
			return nil, request.Context().Err()
		}
		if err := store.DeleteMatching(t.Context(), everyRecord(), fixtureBudget()); !errors.Is(err, vectorstore.ErrScanBudget) {
			t.Fatalf("error = %v, want ErrScanBudget", err)
		}
	})
}
