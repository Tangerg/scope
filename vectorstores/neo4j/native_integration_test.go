//go:build integration

package neo4j

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	native "github.com/neo4j/neo4j-go-driver/v6/neo4j"
	nativeconfig "github.com/neo4j/neo4j-go-driver/v6/neo4j/config"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
	"github.com/Tangerg/scope/core/vectorstore/storetest"
)

type nativeFixture struct {
	driver native.Driver
	label  string
}

func newNativeFixture(t *testing.T) *nativeFixture {
	t.Helper()
	dsn, username, password := os.Getenv("SCOPE_NEO4J_DSN"), os.Getenv("SCOPE_NEO4J_USERNAME"), os.Getenv("SCOPE_NEO4J_PASSWORD")
	if dsn == "" || username == "" || password == "" {
		t.Fatal("SCOPE_NEO4J_DSN, SCOPE_NEO4J_USERNAME and SCOPE_NEO4J_PASSWORD are required with -tags=integration; use an isolated Neo4j 5.18+ server")
	}
	driver, err := native.NewDriver(dsn, native.BasicAuth(username, password, ""), func(cfg *nativeconfig.Config) { cfg.MaxTransactionRetryTime = 2 * time.Second })
	if err != nil {
		t.Fatal(err)
	}
	f := &nativeFixture{driver: driver, label: "ScopeNative_" + rand.Text()}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := driver.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	if err := driver.VerifyConnectivity(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := f.query(ctx, "MATCH (n:"+quoteIdentifier(f.label)+") DETACH DELETE n", nil); err != nil {
			t.Error(err)
		}
		records, err := f.query(ctx, "SHOW CONSTRAINTS YIELD name, labelsOrTypes WHERE labelsOrTypes = [$label] RETURN name", map[string]any{"label": f.label})
		if err != nil {
			t.Error(err)
			return
		}
		for _, record := range records {
			if _, err := f.query(ctx, "DROP CONSTRAINT "+quoteIdentifier(record.Values[0].(string)), nil); err != nil {
				t.Error(err)
			}
		}
	})

	return f
}

func fixtureVector(text string) []float64 {
	vector := []float64{1, 0}
	switch text {
	case "far":
		vector = []float64{0, 1}
	case "zero":
		vector = []float64{0, 0}
	case "overflow":
		vector = []float64{math.MaxFloat64, 0}
	case "different width":
		vector = []float64{1, 0, 0}
	}
	return vector
}

func (n *nativeFixture) config(metric SimilarityFunction, initialize bool) StoreConfig {
	return StoreConfig{Driver: n.driver, Label: n.label, Space: fixtureSpace, Dimensions: 2, Similarity: metric, InitializeSchema: initialize}
}

func (n *nativeFixture) store(t *testing.T, metric SimilarityFunction) *Store {
	t.Helper()
	store, err := NewStore(t.Context(), n.config(metric, true))
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func (n *nativeFixture) query(ctx context.Context, query string, params map[string]any) (records []*native.Record, err error) {
	session := n.driver.NewSession(ctx, native.SessionConfig{})
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		err = errors.Join(err, session.Close(closeCtx))
	}()
	result, err := session.Run(ctx, query, params)
	if err != nil {
		return nil, err
	}
	return result.Collect(ctx)
}

func (n *nativeFixture) clear(t *testing.T) {
	t.Helper()
	if _, err := n.query(t.Context(), "MATCH (n:"+quoteIdentifier(n.label)+") DETACH DELETE n", nil); err != nil {
		t.Fatal(err)
	}
}

func (n *nativeFixture) ids(t *testing.T) []string {
	t.Helper()
	records, err := n.query(t.Context(), "MATCH (n:"+quoteIdentifier(n.label)+") RETURN n.id AS id", nil)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, len(records))
	for i, r := range records {
		ids[i] = r.Values[0].(string)
	}
	slices.Sort(ids)
	return ids
}

type nativeBatcher struct{}

func (nativeBatcher) Batch(_ context.Context, documents []*document.Document) ([][]*document.Document, error) {
	var batches [][]*document.Document
	for chunk := range slices.Chunk(documents, 64) {
		batches = append(batches, chunk)
	}
	return batches, nil
}

func nativeIndex(t *testing.T, store *Store, docs ...*document.Document) {
	t.Helper()
	if err := store.Upsert(t.Context(), fixtureBatch(docs)); err != nil {
		t.Fatal(err)
	}
}

func nativePredicate(t *testing.T, source string) filter.Predicate {
	t.Helper()
	predicate, err := filter.Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	return predicate
}

func TestNativeFilterConformance(t *testing.T) {
	f := newNativeFixture(t)
	store := f.store(t, SimilarityCosine)
	for _, operation := range []string{"search", "delete"} {
		t.Run(operation, func(t *testing.T) {
			storetest.FilterConformance(t, storetest.FilterConfig{Query: func(ctx context.Context, docs []*document.Document, predicate filter.Predicate) ([]string, error) {
				f.clear(t)
				if err := store.Upsert(ctx, fixtureBatch(docs)); err != nil {
					return nil, err
				}
				if operation == "search" {
					response, err := store.QueryByScan(ctx, &vectorstore.Query{Space: fixtureSpace, Values: fixtureVector("query"), Options: vectorstore.SearchOptions{Filter: predicate, TopK: len(docs)}}, fixtureBudget)
					if err != nil {
						return nil, err
					}
					ids := make([]string, len(response.Results))
					for i, result := range response.Results {
						ids[i] = result.Document.ID
					}
					return ids, nil
				}
				if err := store.DeleteMatching(ctx, predicate, fixtureBudget); err != nil {
					return nil, err
				}
				remaining := f.ids(t)
				var deleted []string
				for _, doc := range docs {
					if !slices.Contains(remaining, doc.ID) {
						deleted = append(deleted, doc.ID)
					}
				}
				return deleted, nil
			}})
		})
	}
}

func TestNativeCanonicalRecordsAndTopK(t *testing.T) {
	for _, metric := range []SimilarityFunction{SimilarityCosine, SimilarityEuclidean} {
		t.Run(metric.String(), func(t *testing.T) {
			f := newNativeFixture(t)
			store := f.store(t, metric)
			rows := []*document.Document{
				{ID: "nil", Text: "query"}, {ID: "empty", Text: "query", Metadata: metadata.NewMap()},
				{ID: "raw/路径`", Text: "far", Metadata: modeltest.Metadata(t, map[string]any{"ok": true, "null": nil, "nested": json.RawMessage(`{"values":[null,9007199254740993.0,1e1000]}`), "precise": json.RawMessage(`1.00000000000000001`)})},
				{ID: "closer", Text: "query", Metadata: modeltest.Metadata(t, map[string]bool{"ok": false})},
			}
			nativeIndex(t, store, rows...)
			response, err := store.QueryByScan(t.Context(), &vectorstore.Query{Space: fixtureSpace, Values: fixtureVector("query"), Options: vectorstore.SearchOptions{TopK: len(rows)}}, fixtureBudget)
			if err != nil {
				t.Fatal(err)
			}
			if len(response.Results) != len(rows) {
				t.Fatal(response)
			}
			for _, result := range response.Results {
				source := rows[slices.IndexFunc(rows, func(d *document.Document) bool { return d.ID == result.Document.ID })]
				if !source.Metadata.Equal(result.Document.Metadata) {
					t.Fatalf("roundtrip id=%s metadata=%s want %s", source.ID, result.Document.Metadata, source.Metadata)
				}
			}
			if response.Results[0].Document.ID != "closer" || response.Results[1].Document.ID != "empty" || response.Results[2].Document.ID != "nil" {
				t.Fatal("equal native scores must use ID order", response)
			}
			response, err = store.QueryByScan(t.Context(), &vectorstore.Query{Space: fixtureSpace, Values: fixtureVector("query"), Options: vectorstore.SearchOptions{TopK: 1}}, fixtureBudget)
			if err != nil || len(response.Results) != 1 || response.Results[0].Document.ID != "closer" {
				t.Fatalf("top hit: %v, %v", response, err)
			}
			for _, hit := range response.Results[1:cap(response.Results)] {
				if hit.Document != nil {
					t.Fatalf("top hit retained unselected document %q", hit.Document.ID)
				}
			}
			response, err = store.QueryByScan(t.Context(), &vectorstore.Query{Space: fixtureSpace, Values: fixtureVector("query"), Options: vectorstore.SearchOptions{TopK: 1, Filter: nativePredicate(t, "ok == true")}}, fixtureBudget)
			if err != nil || len(response.Results) != 1 || response.Results[0].Document.ID != "raw/路径`" {
				t.Fatalf("filtered TopK response=%v err=%v", response, err)
			}
			score := response.Results[0].Score
			cutoff := vectorstore.Score(math.Nextafter(float64(score), 1))
			response, err = store.QueryByScan(t.Context(), &vectorstore.Query{Space: fixtureSpace, Values: fixtureVector("query"), Options: vectorstore.SearchOptions{TopK: 1, MinScore: cutoff, Filter: nativePredicate(t, "ok == true")}}, fixtureBudget)
			if err != nil || len(response.Results) != 0 {
				t.Fatalf("threshold response=%v err=%v", response, err)
			}
			// Reindex replaces the whole property projection; no old metadata keys survive.
			nativeIndex(t, store, &document.Document{ID: "raw/路径`", Text: "query", Metadata: metadata.NewMap()})
			if err := store.DeleteIDs(t.Context(), []string{"nil", "unknown"}); err != nil {
				t.Fatal(err)
			}
			if err := store.DeleteMatching(t.Context(), nativePredicate(t, "ok is null"), fixtureBudget); err != nil {
				t.Fatal(err)
			}
			if got := f.ids(t); !slices.Equal(got, []string{"closer"}) {
				t.Fatal(got)
			}
		})
	}
}

func TestNativeScanRejectsInvalidMetadataAndPartialReads(t *testing.T) {
	f := newNativeFixture(t)
	store := f.store(t, SimilarityCosine)
	docs := make([]*document.Document, 2*transactionBatchSize+1)
	for i := range docs {
		docs[i] = &document.Document{ID: fmt.Sprintf("doc-%04d", i), Text: "query", Metadata: modeltest.Metadata(t, map[string]int{"rank": 1})}
	}
	last := docs[len(docs)-1]
	budget := fixtureBudget
	budget.MaxRecords = len(docs)
	if setErr := last.Metadata.Set("rank", "wrong type"); setErr != nil {
		t.Fatal(setErr)
	}
	nativeIndex(t, store, docs...)
	predicate := nativePredicate(t, "rank < 2")
	response, err := store.QueryByScan(t.Context(), &vectorstore.Query{Space: fixtureSpace, Values: fixtureVector("query"), Options: vectorstore.SearchOptions{TopK: 1, MinScore: 1, Filter: predicate}}, budget)
	if response != nil || err == nil || !strings.Contains(err.Error(), last.ID) {
		t.Fatalf("response=%v err=%v", response, err)
	}
	if err = store.DeleteMatching(t.Context(), predicate, budget); err == nil || !strings.Contains(err.Error(), last.ID) {
		t.Fatalf("expected filter failure on %s, got %v", last.ID, err)
	}
	if len(f.ids(t)) != len(docs) {
		t.Fatal("preflight deleted records")
	}
	// Valid large batches cross both native score and delete chunk boundaries.
	nativeIndex(t, store, &document.Document{ID: last.ID, Text: "query", Metadata: modeltest.Metadata(t, map[string]int{"rank": 1})})
	query := &vectorstore.Query{Space: fixtureSpace, Values: fixtureVector("query"), Options: vectorstore.SearchOptions{TopK: len(docs), Filter: predicate}}
	short := budget
	short.MaxRecords--
	if partial, scanErr := store.QueryByScan(t.Context(), query, short); partial != nil || !errors.Is(scanErr, vectorstore.ErrScanBudget) {
		t.Fatalf("partial response=%v err=%v", partial, scanErr)
	}
	if deleteErr := store.DeleteMatching(t.Context(), predicate, short); !errors.Is(deleteErr, vectorstore.ErrScanBudget) {
		t.Fatalf("short delete budget: %v", deleteErr)
	}
	response, err = store.QueryByScan(t.Context(), query, budget)
	if err != nil || len(response.Results) != len(docs) {
		t.Fatalf("response count=%v err=%v", response, err)
	}
	if err := store.DeleteMatching(t.Context(), predicate, budget); err != nil {
		t.Fatal(err)
	}
	if len(f.ids(t)) != 0 {
		t.Fatal("large delete left records")
	}
}

func TestNativeStrictStoredSchema(t *testing.T) {
	f := newNativeFixture(t)
	store := f.store(t, SimilarityCosine)
	for _, mutation := range []string{
		"SET n.`metadata.value` = 'old' REMOVE n.metadata",
		"SET n.foreign = true",
		"SET n.metadata = '{\"value\":1,\"value\":2}'",
		"SET n.embedding = [0.0,0.0]",
		"SET n.embedding = [1,0]",
		"REMOVE n.text",
	} {
		t.Run(mutation, func(t *testing.T) {
			f.clear(t)
			nativeIndex(t, store, &document.Document{ID: "bad", Text: "query"})
			if _, err := f.query(t.Context(), "MATCH (n:"+quoteIdentifier(f.label)+") "+mutation, nil); err != nil {
				t.Fatal(err)
			}
			response, err := store.QueryByScan(t.Context(), &vectorstore.Query{Space: fixtureSpace, Values: fixtureVector("query"), Options: vectorstore.SearchOptions{Filter: nativePredicate(t, "value == 'hidden'"), TopK: 1, MinScore: 1}}, fixtureBudget)
			if response != nil || err == nil {
				t.Fatalf("malformed stored node response=%v err=%v", response, err)
			}
			if err := store.DeleteMatching(t.Context(), nativePredicate(t, "value == 'hidden'"), fixtureBudget); err == nil {
				t.Fatal("delete accepted malformed stored node")
			}
			if len(f.ids(t)) != 1 {
				t.Fatal("malformed preflight mutated nodes")
			}
		})
	}
}

func TestNativeIndexRollsBackLateConstraintFailure(t *testing.T) {
	f := newNativeFixture(t)
	store := f.store(t, SimilarityCosine)
	if _, err := f.query(t.Context(), "CREATE CONSTRAINT FOR (n:"+quoteIdentifier(f.label)+") REQUIRE n.text IS UNIQUE", nil); err != nil {
		t.Fatal(err)
	}
	docs := make([]*document.Document, 2*transactionBatchSize+1)
	for i := range docs {
		docs[i] = &document.Document{ID: fmt.Sprintf("doc-%04d", i), Text: fmt.Sprintf("text-%04d", i)}
	}
	docs[len(docs)-1].Text = docs[0].Text
	if err := store.Upsert(t.Context(), fixtureBatch(docs)); err == nil {
		t.Fatal("accepted late uniqueness violation")
	}
	if got := f.ids(t); len(got) != 0 {
		t.Fatalf("partial publication: %d records", len(got))
	}
	// Native metric validation also rejects vectors before publication.
	for _, text := range []string{"zero", "overflow"} {
		if err := store.Upsert(t.Context(), fixtureBatch([]*document.Document{{ID: "bad", Text: text}})); err == nil {
			t.Fatalf("accepted %s vector", text)
		}
		if len(f.ids(t)) != 0 {
			t.Fatal("invalid vector published")
		}
	}
}

func TestNativeSearchUsesCapturedDocumentAndVector(t *testing.T) {
	f := newNativeFixture(t)
	store := f.store(t, SimilarityCosine)
	nativeIndex(t, store, &document.Document{ID: "captured", Text: "query", Metadata: modeltest.Metadata(t, map[string]string{"value": "before"})})
	meter, err := fixtureBudget.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer meter.Close()
	value, err := store.transact(t.Context(), native.AccessModeRead, func(tx native.ManagedTransaction) (any, error) {
		return store.selectNodes(t.Context(), tx, filter.Predicate{}, false, meter, 1001)
	})
	if err != nil {
		t.Fatal(err)
	}
	node := value.([]*storedNode)[0]
	if _, err = f.query(t.Context(), "MATCH (n:"+quoteIdentifier(f.label)+") SET n.text = 'far', n.embedding = [0.0,1.0], n.metadata = $after", map[string]any{"after": `{"value":"after"}`}); err != nil {
		t.Fatal(err)
	}
	scored, err := store.transact(t.Context(), native.AccessModeRead, func(tx native.ManagedTransaction) (any, error) {
		return store.scoreVectors(t.Context(), tx, [][]float64{node.vector}, []float64{1, 0})
	})
	if err != nil || scored.([]vectorstore.Score)[0] != 1 || node.document.Text != "query" || string(node.document.Metadata.Raw("value")) != `"before"` {
		t.Fatal("captured source changed", err)
	}
	response, err := store.QueryByScan(t.Context(), &vectorstore.Query{Space: fixtureSpace, Values: fixtureVector("query")}, fixtureBudget)
	if first, ok := response.First(); err != nil || !ok || first.Score != 0.5 || first.Document.Text != "far" {
		t.Fatalf("current result=%v err=%v", response, err)
	}
}

func TestNativeDeletePreflightRetainsNodeLock(t *testing.T) {
	f := newNativeFixture(t)
	store := f.store(t, SimilarityCosine)
	nativeIndex(t, store, &document.Document{ID: "locked", Text: "query"})
	selected := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan error, 1)
	abort := errors.New("abort transaction after preflight")
	go func() {
		_, err := store.transact(t.Context(), native.AccessModeWrite, func(tx native.ManagedTransaction) (any, error) {
			meter, err := fixtureBudget.Begin(t.Context())
			if err != nil {
				return nil, err
			}
			defer meter.Close()
			nodes, err := store.selectNodes(t.Context(), tx, filter.Predicate{}, true, meter, 1001)
			if err != nil {
				return nil, err
			}
			if len(nodes) != 1 {
				return nil, fmt.Errorf("got %d locked nodes", len(nodes))
			}
			close(selected)
			select {
			case <-release:
			case <-t.Context().Done():
				return nil, t.Context().Err()
			}
			return nil, abort
		})
		finished <- err
	}()
	select {
	case <-selected:
	case err := <-finished:
		t.Fatal(err)
	case <-time.After(10 * time.Second):
		t.Fatal("preflight not ready")
	}
	writerCtx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	query := "MATCH (n:" + quoteIdentifier(f.label) + " {id:'locked'}) SET n.text = 'replacement' RETURN n.id"
	writerFinished := make(chan error, 1)
	go func() { _, err := f.query(writerCtx, query, nil); writerFinished <- err }()
	observerCtx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	blocked := false
	var observeErr error
	for !blocked && observerCtx.Err() == nil {
		records, err := f.query(observerCtx, "SHOW TRANSACTIONS YIELD currentQuery, status WHERE currentQuery = $query RETURN status", map[string]any{"query": query})
		if err != nil {
			observeErr = err
			break
		}
		for _, record := range records {
			if strings.HasPrefix(record.Values[0].(string), "Blocked by:") {
				blocked = true
			}
		}
		if !blocked {
			select {
			case <-observerCtx.Done():
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	stop()
	close(release)
	if err := <-finished; !errors.Is(err, abort) {
		t.Fatal(err)
	}
	if writerErr := <-writerFinished; writerErr != nil || !blocked || observeErr != nil {
		t.Fatalf("native writer blocked=%v observation=%v writer=%v", blocked, observeErr, writerErr)
	}
	records, err := f.query(t.Context(), "MATCH (n:"+quoteIdentifier(f.label)+" {id:'locked'}) RETURN n.text", nil)
	if err != nil || len(records) != 1 || records[0].Values[0] != "replacement" {
		t.Fatalf("records=%v err=%v", records, err)
	}
}

func TestNativeConstructorAndCancellation(t *testing.T) {
	f := newNativeFixture(t)
	if store, err := NewStore(t.Context(), f.config(SimilarityCosine, false)); store != nil || err == nil {
		t.Fatalf("missing constraint store=%v err=%v", store, err)
	}
	store := f.store(t, SimilarityCosine)
	if _, err := NewStore(t.Context(), f.config(SimilarityCosine, false)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	response, err := store.QueryByScan(ctx, &vectorstore.Query{Space: fixtureSpace, Values: fixtureVector("query")}, fixtureBudget)
	if response != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("response=%v err=%v", response, err)
	}
	if err := store.DeleteIDs(ctx, []string{"missing"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if store, err := NewStore(ctx, f.config(SimilarityCosine, true)); store != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("store=%v err=%v", store, err)
	}
}

func TestNativeConstraintBindsSpaceAndDimensions(t *testing.T) {
	f := newNativeFixture(t)
	f.store(t, SimilarityCosine)
	foreign := f.config(SimilarityCosine, false)
	foreign.Space = "foreign"
	wider := f.config(SimilarityCosine, true)
	wider.Dimensions++
	for _, config := range []StoreConfig{foreign, wider} {
		if store, err := NewStore(t.Context(), config); store != nil || !errors.Is(err, vectorstore.ErrIncompatibleSpace) {
			t.Fatalf("space %q, dimensions %d: store=%v err=%v", config.Space, config.Dimensions, store, err)
		}
	}
}

func TestNativeConfiguredPropertiesAndVectorDimensions(t *testing.T) {
	f := newNativeFixture(t)
	config := f.config(SimilarityEuclidean, true)
	config.IDProperty, config.TextProperty, config.MetadataProperty, config.EmbeddingProperty = "key", "content", "facts", "vector"
	store, err := NewStore(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	nativeIndex(t, store, &document.Document{ID: "original", Text: "query", Metadata: modeltest.Metadata(t, map[string]json.RawMessage{"value": json.RawMessage(`{"nested":true}`)})})
	response, err := store.QueryByScan(t.Context(), &vectorstore.Query{Space: fixtureSpace, Values: fixtureVector("query"), Options: vectorstore.SearchOptions{Filter: nativePredicate(t, "value['nested'] == true")}}, fixtureBudget)
	if first, ok := response.First(); err != nil || !ok || first.Document.ID != "original" {
		t.Fatalf("custom properties response=%v err=%v", response, err)
	}
	response, err = store.QueryByScan(t.Context(), &vectorstore.Query{Space: fixtureSpace, Values: fixtureVector("different width")}, fixtureBudget)
	if response != nil || err == nil {
		t.Fatalf("different dimensions response=%v err=%v", response, err)
	}
	if err = store.DeleteMatching(t.Context(), nativePredicate(t, "value['nested'] == true"), fixtureBudget); err != nil {
		t.Fatal(err)
	}
	records, err := f.query(t.Context(), "MATCH (n:"+quoteIdentifier(f.label)+") RETURN count(n)", nil)
	if err != nil || len(records) != 1 || records[0].Values[0] != int64(0) {
		t.Fatalf("records=%v err=%v", records, err)
	}
}

func fixtureBatch(docs []*document.Document) *vectorstore.Batch {
	b := &vectorstore.Batch{Space: fixtureSpace}
	for _, d := range docs {
		b.Records = append(b.Records, vectorstore.Record{Document: d, Values: fixtureVector(d.Text)})
	}
	return b
}
