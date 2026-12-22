package typesense

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/typesense/typesense-go/v3/typesense/api"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
	"github.com/Tangerg/scope/core/vectorstore/storetest"
)

const fixtureSpace vectorstore.SpaceID = "typesense-fixture"

func fixtureBudget() vectorstore.ScanBudget {
	return vectorstore.ScanBudget{MaxRecords: 10000, MaxBytes: 64 << 20, Timeout: time.Minute}
}

func fixtureVector(_ string) []float64 { return []float64{1, 0} }

func fixtureBatch(docs []*document.Document) *vectorstore.Batch {
	r := make([]vectorstore.Record, len(docs))
	for i, doc := range docs {
		r[i] = vectorstore.Record{Document: doc, Values: fixtureVector("")}
	}
	return &vectorstore.Batch{Space: fixtureSpace, Records: r}
}

func fixtureQuery(text string, opts vectorstore.SearchOptions) *vectorstore.Query {
	q := &vectorstore.Query{Space: fixtureSpace, Values: fixtureVector(text), Options: opts}
	if opts.Mode == vectorstore.SearchModeHybrid {
		q.LexicalText = text
	}
	return q
}

type countedBody struct {
	io.ReadCloser
	closed *atomic.Int64
}

func (c *countedBody) Close() error { c.closed.Add(1); return c.ReadCloser.Close() }

type countingTransport struct{ responses, closed *atomic.Int64 }

func (c countingTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := http.DefaultTransport.RoundTrip(request)
	if err == nil {
		c.responses.Add(1)
		response.Body = &countedBody{ReadCloser: response.Body, closed: c.closed}
	}
	return response, err
}

type protocolFixture struct {
	t                 *testing.T
	mu                sync.Mutex
	server            *httptest.Server
	client            *api.Client
	schema            map[string]any
	records           map[string]json.RawMessage
	responses, closed atomic.Int64
	imports           int
	queries           []searchQuery
	deletes           []string
	searchScript      []json.RawMessage
	exportOverride    *string
	importOverride    *string
	deleteOverride    *string
}

func newProtocolFixture(t *testing.T) *protocolFixture {
	t.Helper()
	fixture := &protocolFixture{t: t, schema: map[string]any{"name": "documents", "fields": []any{map[string]any{"name": "content", "type": "string", "index": true, "store": true}, map[string]any{"name": "metadata", "type": "string", "index": false, "store": true}, map[string]any{"name": "embedding", "type": "float[]", "num_dim": 2, "vec_dist": "cosine", "index": true, "store": true}}}, records: make(map[string]json.RawMessage)}
	fixture.schema["fields"] = append(fixture.schema["fields"].([]any), map[string]any{"name": fixtureSpace.StorageKey(), "type": "string", "optional": true, "index": false})
	fixture.server = httptest.NewServer(http.HandlerFunc(fixture.serveHTTP))
	t.Cleanup(fixture.server.Close)
	var err error
	fixture.client, err = api.NewClient(fixture.server.URL, api.WithHTTPClient(&http.Client{Transport: countingTransport{responses: &fixture.responses, closed: &fixture.closed}}))
	if err != nil {
		t.Fatal(err)
	}
	return fixture
}

func (p *protocolFixture) store() *Store {
	p.t.Helper()
	store, err := NewStore(p.t.Context(), StoreConfig{Client: p.client, CollectionName: "documents", Space: fixtureSpace})
	if err != nil {
		p.t.Fatal(err)
	}
	return store
}

func (p *protocolFixture) serveHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodGet && r.URL.Path == "/collections/documents" {
		p.respond(w, p.schema)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/export") {
		if p.exportOverride != nil {
			io.WriteString(w, *p.exportOverride)
			return
		}
		for _, key := range slices.Sorted(maps.Keys(p.records)) {
			w.Write(p.project(p.records[key], r.URL.Query().Get("include_fields")))
			io.WriteString(w, "\n")
		}
		return
	}
	if strings.HasSuffix(r.URL.Path, "/import") {
		p.imports++
		if r.URL.Query().Get("action") != "upsert" {
			p.t.Errorf("import action = %q", r.URL.RawQuery)
		}
		var replies strings.Builder
		decoder := jsontext.NewDecoder(r.Body)
		for {
			value, err := decoder.ReadValue()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				p.t.Error(err)
				w.WriteHeader(400)
				return
			}
			var record storedRecord
			if err = jsonv2.Unmarshal(value, &record); err != nil || record.ID == "" {
				p.t.Errorf("native import = %#v, %v", record, err)
				w.WriteHeader(400)
				return
			}
			p.records[record.ID] = slices.Clone(value)
			if p.importOverride == nil {
				fmt.Fprintf(&replies, "{\"id\":%q,\"success\":true}\n", record.ID)
			}
		}
		if p.importOverride != nil {
			io.WriteString(w, *p.importOverride)
		} else {
			io.WriteString(w, replies.String())
		}
		return
	}
	if r.Method == http.MethodDelete {
		filterBy := r.URL.Query().Get("filter_by")
		if !strings.HasPrefix(filterBy, "id:=[") || !strings.HasSuffix(filterBy, "]") {
			p.t.Errorf("native explicit deletion = %q", filterBy)
			w.WriteHeader(400)
			return
		}
		count := 0
		for _, key := range strings.Split(strings.TrimSuffix(strings.TrimPrefix(filterBy, "id:=["), "]"), ",") {
			p.deletes = append(p.deletes, key)
			if _, ok := p.records[key]; ok {
				count++
				delete(p.records, key)
			}
		}
		if p.deleteOverride != nil {
			io.WriteString(w, *p.deleteOverride)
		} else {
			p.respond(w, map[string]int{"num_deleted": count})
		}
		return
	}
	if r.URL.Path != "/multi_search" {
		p.t.Errorf("unexpected native operation: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(400)
		return
	}
	var wire struct {
		Searches []searchQuery `json:"searches"`
	}
	if err := jsonv2.UnmarshalRead(r.Body, &wire); err != nil || len(wire.Searches) != 1 {
		p.t.Errorf("multi_search = %#v, %v", wire, err)
		w.WriteHeader(400)
		return
	}
	query := wire.Searches[0]
	p.queries = append(p.queries, query)
	if query.EnableCurations || query.EnableOverrides != nil {
		p.t.Error("curation can originate ranked hits")
	}
	if len(p.searchScript) > 0 {
		value := p.searchScript[0]
		p.searchScript = p.searchScript[1:]
		w.Write(value)
		return
	}
	if query.IncludeFields == nil {
		p.t.Error("search requested stored vectors")
	}
	keys := slices.Sorted(maps.Keys(p.records))
	if query.FilterBy != nil {
		source := *query.FilterBy
		if !strings.HasPrefix(source, "id:=[") || !strings.HasSuffix(source, "]") {
			p.t.Errorf("native user predicate received: %s", source)
			w.WriteHeader(400)
			return
		}
		allowed := strings.Split(strings.TrimSuffix(strings.TrimPrefix(source, "id:=["), "]"), ",")
		keys = slices.DeleteFunc(keys, func(key string) bool { return !slices.Contains(allowed, key) })
	}
	topK := 0
	if query.VectorQuery != nil {
		source := *query.VectorQuery
		offset := strings.Index(source, "k: ")
		if offset >= 0 {
			fmt.Sscanf(source[offset:], "k: %d", &topK)
		}
	}
	keys = keys[:min(len(keys), topK)]
	size := *query.PerPage
	offset := (*query.Page - 1) * size
	end := min(len(keys), offset+size)
	hits := make([]any, 0, end-offset)
	for _, key := range keys[offset:end] {
		hits = append(hits, map[string]any{"document": p.project(p.records[key], *query.IncludeFields), "vector_distance": 0})
	}
	p.respond(w, map[string]any{"results": []any{map[string]any{"found": len(keys), "hits": hits, "search_cutoff": false}}})
}

func (p *protocolFixture) project(record json.RawMessage, include string) json.RawMessage {
	var fields map[string]json.RawMessage
	if err := jsonv2.Unmarshal(record, &fields); err != nil {
		p.t.Error(err)
	}
	maps.DeleteFunc(fields, func(name string, _ json.RawMessage) bool {
		return !slices.Contains(strings.Split(include, ","), name)
	})
	return mustJSON(p.t, fields)
}

func (p *protocolFixture) respond(w http.ResponseWriter, value any) {
	if err := jsonv2.MarshalWrite(w, value); err != nil {
		p.t.Error(err)
	}
}

func mustJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	raw, err := jsonv2.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func nativeRecord(t *testing.T, doc *document.Document) json.RawMessage {
	t.Helper()
	record, err := encodeDocument(doc)
	if err != nil {
		t.Fatal(err)
	}
	record.Embedding = []float32{1, 0}
	return mustJSON(t, record)
}

func TestNativeIDSelectionHasCoreFilterSemantics(t *testing.T) {
	fixture := newProtocolFixture(t)
	store := fixture.store()
	storetest.FilterConformance(t, storetest.FilterConfig{Query: func(ctx context.Context, docs []*document.Document, predicate filter.Predicate) ([]string, error) {
		fixture.mu.Lock()
		clear(fixture.records)
		fixture.mu.Unlock()
		if err := store.Upsert(ctx, fixtureBatch(docs)); err != nil {
			return nil, err
		}
		response, err := store.QueryByScan(ctx, fixtureQuery("query", vectorstore.SearchOptions{Filter: predicate, TopK: len(docs)}), fixtureBudget())
		if err != nil {
			return nil, err
		}
		ids := make([]string, len(response.Results))
		for i, hit := range response.Results {
			ids[i] = hit.Document.ID
		}
		return ids, nil
	}})
	if fixture.responses.Load() != fixture.closed.Load() {
		t.Fatalf("closed %d of %d native responses", fixture.closed.Load(), fixture.responses.Load())
	}
}

func TestCoreMetadataAndIdentityRoundtrip(t *testing.T) {
	fixture := newProtocolFixture(t)
	store := fixture.store()
	for _, id := range []string{"one", " spaced ", "*", "back`tick", "trailing\\", "a/b?x", "中文🙂"} {
		for _, facts := range []metadata.Map{{}, metadata.NewMap(), modeltest.Metadata(t, map[string]any{"large": json.Number("9007199254740993"), "nested": json.RawMessage(`{"decimal":1.0000000000000000001,"huge":1e1000}`), "content": "user fact"})} {
			fixture.mu.Lock()
			clear(fixture.records)
			fixture.mu.Unlock()
			if err := store.Upsert(t.Context(), fixtureBatch([]*document.Document{{ID: id, Text: "text", Metadata: facts}})); err != nil {
				t.Fatal(err)
			}
			response, err := store.QueryByScan(t.Context(), fixtureQuery("query", vectorstore.SearchOptions{Filter: filter.IsNull("unused")}), fixtureBudget())
			if err != nil {
				t.Fatal(err)
			}
			if len(response.Results) != 1 || response.Results[0].Document.ID != id || !facts.Equal(response.Results[0].Document.Metadata) {
				t.Fatalf("roundtrip changed original facts: %#v", response)
			}
			if err = store.DeleteIDs(t.Context(), []string{id, id, "unknown"}); err != nil {
				t.Fatal(err)
			}
			if len(fixture.records) != 0 {
				t.Fatal("explicit deletion missed encoded identity")
			}
		}
	}
	if fixture.responses.Load() != fixture.closed.Load() {
		t.Fatal("native response body leaked")
	}
}

func TestUpsertPreflightsAllRecords(t *testing.T) {
	for _, fault := range []string{"dimension", "overflow", "underflow", "metadata"} {
		t.Run(fault, func(t *testing.T) {
			f := newProtocolFixture(t)
			s := f.store()
			b := fixtureBatch([]*document.Document{{ID: "one", Text: "first"}, {ID: "two", Text: "second"}})
			switch fault {
			case "dimension":
				b.Records[1].Values = []float64{1}
			case "overflow":
				b.Records[1].Values = []float64{1e100, 0}
			case "underflow":
				b.Records[1].Values = []float64{1e-100, 0}
			case "metadata":
				b.Records[1].Document.Metadata = modeltest.Metadata(t, map[string]bool{document.StoredProvenanceKey: true})
			}
			if err := s.Upsert(t.Context(), b); err == nil || f.imports != 0 {
				t.Fatal(err, f.imports)
			}
		})
	}
}

func TestImportRequiresIdentifiedNativeAcknowledgments(t *testing.T) {
	for _, tc := range []struct {
		body                   string
		ack, rejected, unknown int
	}{
		{"{\"id\":\"dHdv\",\"success\":true}\n{\"id\":\"b25l\",\"success\":true}", 2, 0, 0},
		{"{\"id\":\"b25l\",\"success\":true}", 1, 0, 1},
		{"{\"id\":\"b25l\",\"success\":true}\n{\"id\":\"dHdv\",\"success\":false}", 1, 1, 0},
		{"{\"success\":true}\n{}", 0, 0, 2},
		{"{\"id\":\"b25l\",\"success\":true}\n{\"id\":\"b25l\",\"success\":false}", 0, 0, 2},
		{"{\"id\":\"b25l\",\"success\":true}\ntruncated", 1, 0, 1},
		{"{\"id\":\"b25l\",\"success\":true}\n{\"id\":\"b25l\",\"success\":false}\n{\"id\":\"b25l\",\"success\":true}\n{\"id\":\"dHdv\",\"success\":true}", 1, 0, 1},
		{"{\"id\":\"b25l\"}\n{\"id\":\"b25l\",\"success\":true}\n{\"id\":\"dHdv\",\"success\":false}", 0, 1, 1},
	} {
		t.Run(tc.body, func(t *testing.T) {
			f := newProtocolFixture(t)
			f.importOverride = &tc.body
			s := f.store()
			err := s.Upsert(t.Context(), fixtureBatch([]*document.Document{{ID: "one", Text: "first"}, {ID: "two", Text: "second"}}))
			if tc.ack == 2 {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			w, ok := errors.AsType[*vectorstore.WriteError](err)
			if !ok || len(w.Outcome().Acknowledged) != tc.ack || len(w.Outcome().Rejected) != tc.rejected || len(w.Outcome().Unconfirmed) != tc.unknown {
				t.Fatalf("incorrect evidence: %#v (%v)", w, err)
			}
		})
	}
}
