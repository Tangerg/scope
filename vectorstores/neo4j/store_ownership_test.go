package neo4j

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	native "github.com/neo4j/neo4j-go-driver/v6/neo4j"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

func TestDocumentPropertiesPreserveCoreMetadata(t *testing.T) {
	store := &Store{dimensions: 2, idProperty: "id", textProperty: "text", metadataProperty: "metadata", embeddingProperty: "embedding"}
	cases := []metadata.Map{{}, metadata.NewMap(), modeltest.Metadata(t, map[string]any{"nested": json.RawMessage(`{"value":[null,1e1000,"\u0061"]}`), "decimal": json.RawMessage(`1.00000000000000001`), "exponent": json.RawMessage(`9007199254740993.0`), "null": nil})}
	for _, values := range cases {
		properties, err := store.documentProperties(&document.Document{ID: "id", Text: "hello", Metadata: values}, []float64{1, 0})
		if err != nil {
			t.Fatal(err)
		}
		if len(properties) != 4 || properties["id"] != "id" || properties["text"] != "hello" {
			t.Fatalf("properties=%v", properties)
		}
		var decoded metadata.Map
		if err := jsonv2.Unmarshal([]byte(properties["metadata"].(string)), &decoded); err != nil {
			t.Fatal(err)
		}
		want := values.Clone()
		if want.Has("nested") {
			if setErr := want.Set("nested", json.RawMessage(`{"value":[null,1e1000,"a"]}`)); setErr != nil {
				t.Fatal(setErr)
			}
		}
		if !want.Equal(decoded) {
			t.Fatalf("metadata=%s want %s", decoded, want)
		}
	}
}

type nilDriver struct{ native.Driver }

func TestConfigDefaultsAndValidation(t *testing.T) {
	valid := StoreConfig{Driver: &testDriver{}, Space: fixtureSpace, Dimensions: 2}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	valid.applyDefaults()
	for _, name := range []string{"Label", "IDProperty", "TextProperty", "EmbeddingProperty", "MetadataProperty"} {
		config := valid
		reflect.ValueOf(&config).Elem().FieldByName(name).SetString("bad`name")
		if err := config.Validate(); err == nil {
			t.Fatalf("accepted invalid %s", name)
		}
	}
	for _, name := range []string{"TextProperty", "EmbeddingProperty", "MetadataProperty"} {
		config := valid
		reflect.ValueOf(&config).Elem().FieldByName(name).SetString(valid.IDProperty)
		if err := config.Validate(); err == nil {
			t.Fatalf("accepted colliding %s", name)
		}
	}
	invalid := []StoreConfig{valid, valid, valid, valid, valid}
	invalid[0].Driver = nil
	invalid[1].Space = ""
	invalid[2].Dimensions = 0
	invalid[3].Similarity = "wrong"
	invalid[4].Driver = (*nilDriver)(nil)
	for _, config := range invalid {
		if err := config.Validate(); err == nil {
			t.Fatal("accepted invalid config")
		}
	}
	if SimilarityCosine.String() != "cosine" || !SimilarityEuclidean.Valid() {
		t.Fatal("invalid similarity contract")
	}
	if got := quoteIdentifier("a`b"); got != "`a``b`" {
		t.Fatal(got)
	}
}

func recordWith(columns map[string]any) *native.Record {
	record := &native.Record{}
	for name, value := range columns {
		record.Keys = append(record.Keys, name)
		record.Values = append(record.Values, value)
	}
	return record
}

func TestDecodeRejectsMalformedNodes(t *testing.T) {
	doc, err := decodeDocument(recordWith(map[string]any{"id": "original", "metadata": `{"value":1e1000}`}))
	if err != nil || doc.ID != "original" || string(doc.Metadata.Raw("value")) != "1e1000" {
		t.Fatalf("document=%+v err=%v", doc, err)
	}
	for _, columns := range []map[string]any{
		{"metadata": `{}`}, {"id": nil, "metadata": `{}`}, {"id": 7, "metadata": `{}`},
		{"id": "x"}, {"id": "x", "metadata": nil}, {"id": "x", "metadata": map[string]any{}},
		{"id": "x", "metadata": `{"a":1,"a":2}`}, {"id": "x", "metadata": `[]`},
	} {
		if _, err := decodeDocument(recordWith(columns)); err == nil {
			t.Fatalf("accepted malformed node %v", columns)
		}
	}
}

type testDriver struct {
	session *testSession
	config  native.SessionConfig
}

func (t *testDriver) NewSession(_ context.Context, config native.SessionConfig) native.Session {
	t.config = config
	return t.session
}

type testSession struct {
	native.Session
	transaction testTransaction
	commitErr   error
	closeErr    error
	workErr     error
	closed      bool
}

func (t *testSession) ExecuteRead(ctx context.Context, work native.ManagedTransactionWork, _ ...func(*native.TransactionConfig)) (any, error) {
	if t.workErr != nil {
		return nil, t.workErr
	}
	value, err := work(&t.transaction)
	if err != nil {
		return nil, err
	}
	return value, t.commitErr
}

func (t *testSession) ExecuteWrite(ctx context.Context, work native.ManagedTransactionWork, _ ...func(*native.TransactionConfig)) (any, error) {
	return t.ExecuteRead(ctx, work)
}

func (t *testSession) Close(ctx context.Context) error {
	t.closed = ctx.Err() == nil
	return t.closeErr
}

type statement struct {
	text   string
	params map[string]any
}

// testTransaction answers each statement with answer and records it.
type testTransaction struct {
	native.ManagedTransaction
	answer     func(statement) []*native.Record
	statements []statement
}

func (t *testTransaction) Run(_ context.Context, text string, params map[string]any) (native.Result, error) {
	run := statement{text: text, params: params}
	t.statements = append(t.statements, run)
	return &testResult{records: t.answer(run)}, nil
}

type testResult struct {
	native.Result
	records []*native.Record
	next    int
}

func (t *testResult) Next(context.Context) bool {
	t.next++
	return t.next <= len(t.records)
}

func (t *testResult) Record() *native.Record { return t.records[t.next-1] }

func (t *testResult) Err() error { return nil }

func fixtureStore(session *testSession) *Store {
	config := StoreConfig{Driver: &testDriver{session: session}, Space: fixtureSpace, Dimensions: 2}
	config.applyDefaults()
	return &Store{
		driver: config.Driver, label: config.Label, space: config.Space, dimensions: config.Dimensions, similarity: config.Similarity,
		idProperty: config.IDProperty, textProperty: config.TextProperty, metadataProperty: config.MetadataProperty, embeddingProperty: config.EmbeddingProperty,
	}
}

func TestQueryScoresNodesInTheScanningStatement(t *testing.T) {
	session := &testSession{}
	session.transaction.answer = func(run statement) []*native.Record {
		if !strings.HasPrefix(run.text, "MATCH") {
			return []*native.Record{recordWith(map[string]any{"score": 1.0})}
		}
		var records []*native.Record
		for _, node := range []struct {
			id, tag string
			score   float64
		}{{"low", "yes", 0.2}, {"skipped", "no", 1}, {"high", "yes", 0.9}} {
			records = append(records, recordWith(map[string]any{"id": node.id, "metadata": `{"tag":"` + node.tag + `"}`, "text": "text of " + node.id, "score": node.score}))
		}
		return records
	}
	store := fixtureStore(session)
	query := &vectorstore.Query{Space: fixtureSpace, Values: []float64{1, 0}, Options: vectorstore.SearchOptions{TopK: 2, Filter: filter.EQ("tag", "yes")}}
	response, err := store.QueryByScan(t.Context(), query, fixtureBudget)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Results) != 2 || response.Results[0].Document.Text != "text of high" || response.Results[0].Score != 0.9 || response.Results[1].Document.ID != "low" {
		t.Fatalf("response=%+v", response.Results)
	}
	if len(session.transaction.statements) != 2 {
		t.Fatalf("query ran %d statements, want its admission and one scan", len(session.transaction.statements))
	}
}

func TestQueryRejectsANodeWithoutAScore(t *testing.T) {
	session := &testSession{}
	session.transaction.answer = func(run statement) []*native.Record {
		if !strings.HasPrefix(run.text, "MATCH") {
			return []*native.Record{recordWith(map[string]any{"score": 1.0})}
		}
		return []*native.Record{recordWith(map[string]any{"id": "x", "metadata": `{}`, "text": "text", "score": nil})}
	}
	response, err := fixtureStore(session).QueryByScan(t.Context(), &vectorstore.Query{Space: fixtureSpace, Values: []float64{1, 0}}, fixtureBudget)
	if response != nil || err == nil {
		t.Fatalf("response=%v err=%v", response, err)
	}
}

func TestUpsertReportsOnlyACommitAsUnconfirmed(t *testing.T) {
	commitFailure := errors.New("connection lost during commit")
	for _, test := range []struct {
		name        string
		score       any
		commitErr   error
		unconfirmed bool
	}{
		{name: "unmeasurable vector", score: nil},
		{name: "commit failure", score: 1.0, commitErr: commitFailure, unconfirmed: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			session := &testSession{commitErr: test.commitErr}
			session.transaction.answer = func(statement) []*native.Record {
				return []*native.Record{recordWith(map[string]any{"score": test.score})}
			}
			batch := &vectorstore.Batch{Space: fixtureSpace, Records: []vectorstore.Record{{Document: &document.Document{ID: "x", Text: "text"}, Values: []float64{1, 0}}}}
			err := fixtureStore(session).Upsert(t.Context(), batch)
			if err == nil || !errors.Is(err, test.commitErr) && test.commitErr != nil {
				t.Fatalf("err=%v", err)
			}
			var writeErr *vectorstore.WriteError
			if errors.As(err, &writeErr) != test.unconfirmed || test.unconfirmed && !slices.Equal(writeErr.Outcome().Unconfirmed, []string{"x"}) {
				t.Fatalf("write outcome of %v", err)
			}
			if len(session.transaction.statements) != 1 {
				t.Fatalf("upsert ran %d statements for one batch", len(session.transaction.statements))
			}
		})
	}
}

func TestTransactionReturnsCloseAndCancellationErrors(t *testing.T) {
	closeFailure, workFailure := errors.New("close failure"), errors.New("work failure")
	for _, mode := range []native.AccessMode{native.AccessModeRead, native.AccessModeWrite} {
		session := &testSession{closeErr: closeFailure, workErr: workFailure}
		driver := &testDriver{session: session}
		store := &Store{driver: driver, database: "isolated"}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		value, err := store.transact(ctx, mode, func(native.ManagedTransaction) (any, error) { t.Fatal("work called"); return nil, nil })
		if value != nil || !errors.Is(err, closeFailure) || !errors.Is(err, workFailure) || !errors.Is(err, context.Canceled) || !session.closed {
			t.Fatalf("value=%v err=%v closed=%v", value, err, session.closed)
		}
		if driver.config.DatabaseName != "isolated" || driver.config.AccessMode != mode {
			t.Fatal(driver.config)
		}
	}
	session := &testSession{}
	store := &Store{driver: &testDriver{session: session}}
	value, err := store.transact(t.Context(), native.AccessModeRead, func(native.ManagedTransaction) (any, error) { return "result", nil })
	if err != nil || value != "result" || !session.closed {
		t.Fatalf("value=%v err=%v", value, err)
	}
}

func TestInvalidRequestsFailBeforeDriver(t *testing.T) {
	// Invalid requests and unsupported modes are also exercised by storetest.Run.
	store := &Store{space: fixtureSpace, dimensions: 2}
	if err := store.Upsert(t.Context(), nil); err == nil {
		t.Fatal("accepted nil")
	}
	response, searchErr := store.QueryByScan(t.Context(), &vectorstore.Query{Space: fixtureSpace, Values: []float64{1, 0}, LexicalText: "q", Options: vectorstore.SearchOptions{Mode: vectorstore.SearchModeHybrid}}, fixtureBudget)
	if response != nil || !errors.Is(searchErr, vectorstore.ErrUnsupportedSearchMode) {
		t.Fatalf("response=%v err=%v", response, searchErr)
	}
	if err := store.DeleteMatching(t.Context(), filter.Predicate{}, fixtureBudget); !errors.Is(err, filter.ErrMissingPredicate) {
		t.Fatal(err)
	}
	if err := store.DeleteIDs(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	_, err := store.documentProperties(&document.Document{ID: "x", Metadata: modeltest.Metadata(t, map[string]bool{document.StoredProvenanceKey: true})}, nil)
	if !errors.Is(err, document.ErrInvalidDocument) {
		t.Fatal(err)
	}
}

const fixtureSpace vectorstore.SpaceID = "fixture.v1"

var fixtureBudget = vectorstore.ScanBudget{MaxRecords: 1000, MaxBytes: 16 << 20, Timeout: time.Minute}

func TestUnindexedLabelCannotPromiseANativeQuery(t *testing.T) {
	s := &Store{space: fixtureSpace, dimensions: 2}
	if _, ok := any(s).(vectorstore.Querier); ok {
		t.Fatal("unindexed label advertised an index")
	}
	if _, err := s.QueryByScan(t.Context(), &vectorstore.Query{Space: "foreign", Values: []float64{0, 1}}, fixtureBudget); !errors.Is(err, vectorstore.ErrIncompatibleSpace) {
		t.Fatal(err)
	}
	if _, err := s.QueryByScan(t.Context(), &vectorstore.Query{Space: fixtureSpace, Values: []float64{0, 1}}, vectorstore.ScanBudget{}); err == nil {
		t.Fatal("unbudgeted full label read")
	}
	batch := &vectorstore.Batch{Space: fixtureSpace, Records: []vectorstore.Record{{Document: &document.Document{ID: "doc", Text: "x"}, Values: []float64{1}}}}
	if err := s.Upsert(t.Context(), batch); !errors.Is(err, vectorstore.ErrIncompatibleSpace) {
		t.Fatal(err)
	}
}
