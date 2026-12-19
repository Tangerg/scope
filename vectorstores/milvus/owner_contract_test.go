package milvus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/milvus-io/milvus-proto/go-api/v3/milvuspb"
	"github.com/milvus-io/milvus-proto/go-api/v3/schemapb"
	"github.com/milvus-io/milvus/client/v3/entity"

	"github.com/Tangerg/scope/core/document"

	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
	"github.com/Tangerg/scope/core/vectorstore/storetest"
)

func mustPredicate(t *testing.T, source string) filter.Predicate {
	t.Helper()
	predicate, err := filter.Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	return predicate
}

func TestNativeFilterConformance(t *testing.T) {
	storetest.FilterConformance(t, storetest.FilterConfig{Query: func(ctx context.Context, docs []*document.Document, predicate filter.Predicate) ([]string, error) {
		store, service := indexedStore(t, entity.COSINE, docs, nil)
		response, err := store.QueryByScan(ctx, &vectorstore.Query{Space: fixtureSpace, Values: fixtureVector("q"), Options: vectorstore.SearchOptions{Filter: predicate, TopK: len(docs)}}, fixtureBudget())
		if err != nil {
			return nil, err
		}
		var ids []string
		for _, hit := range response.Results {
			ids = append(ids, hit.Document.ID)
		}
		if err := store.DeleteIDs(ctx, ids); err != nil {
			return nil, err
		}
		if len(service.records) != len(docs)-len(ids) {
			return nil, errors.New("native deletion changed unexpected identities")
		}
		for _, record := range service.records {
			if slices.Contains(ids, record.id) {
				return nil, errors.New("native deletion retained a selected identity")
			}
		}
		return ids, nil
	}})
}

func TestNativeMetadataAndIdentitiesRoundTrip(t *testing.T) {
	docs := []*document.Document{
		{ID: "nil", Text: "nil", Metadata: metadata.Map{}}, {ID: "empty", Text: "empty", Metadata: metadata.NewMap()},
		{ID: "quoted\"\\🙂", Text: "native", Metadata: modeltest.Metadata(t, map[string]any{"huge": json.RawMessage(`1e1000`), "exact": json.RawMessage(`1.00000000000000001`), "$native.key": json.RawMessage(`{"nested":[null,{},9007199254740993]}`), "id": "business ID"})},
	}
	store, service := indexedStore(t, entity.IP, docs, nil)
	response, err := store.Query(t.Context(), &vectorstore.Query{Space: fixtureSpace, Values: fixtureVector("q"), Options: vectorstore.SearchOptions{TopK: len(docs)}})
	if err != nil {
		t.Fatal(err)
	}
	for _, doc := range docs {
		if !slices.ContainsFunc(response.Results, func(hit *vectorstore.SearchResult) bool {
			return hit.Document.ID == doc.ID && hit.Document.Text == doc.Text && hit.Document.Metadata.Equal(doc.Metadata)
		}) {
			t.Fatalf("changed metadata: %v", doc)
		}
	}
	replacement := &document.Document{ID: docs[2].ID, Text: "replacement", Metadata: modeltest.Metadata(t, map[string]bool{"new": true})}
	if err := store.Upsert(t.Context(), fixtureBatch([]*document.Document{replacement})); err != nil {
		t.Fatal(err)
	}
	if len(service.records) != 3 {
		t.Fatalf("replacement added identity: %v", service.records)
	}
	if err := store.DeleteIDs(t.Context(), []string{replacement.ID, replacement.ID, "unknown"}); err != nil {
		t.Fatal(err)
	}
	if len(service.records) != 2 {
		t.Fatalf("literal deletion changed identities: %v", service.records)
	}
}

func TestNativePolicyOwnsScoresAndRejectsBadSchema(t *testing.T) {
	store, service := indexedStore(t, entity.IP, []*document.Document{{ID: "one", Text: "one"}}, nil)
	service.records[0].vector = []float32{8, 0}
	response, err := store.Query(t.Context(), &vectorstore.Query{Space: fixtureSpace, Values: fixtureVector("q")})
	if err != nil || len(response.Results) != 1 || response.Results[0].Score != vectorstore.ScoreFromInnerProduct(8) {
		t.Fatalf("native inner product did not own the score: %v %v", response, err)
	}
	for _, corrupt := range []string{"old metadata", "extra field", "missing field", "automatic ID", "dynamic", "nullable", "default", "width", "duplicate field", "unknown metric"} {
		t.Run(corrupt, func(t *testing.T) {
			service := newNativeService(entity.COSINE)
			switch corrupt {
			case "old metadata":
				service.schema.Fields[2].DataType = schemapb.DataType_JSON
			case "extra field":
				service.schema.Fields = append(service.schema.Fields, entity.NewField().WithName("metadata_filter").WithDataType(entity.FieldTypeJSON).ProtoMessage())
			case "missing field":
				service.schema.Fields = service.schema.Fields[:3]
			case "automatic ID":
				service.schema.Fields[0].AutoID = true
			case "dynamic":
				service.schema.EnableDynamicField = true
			case "nullable":
				service.schema.Fields[2].Nullable = true
			case "default":
				service.schema.Fields[2].DefaultValue = &schemapb.ValueField{Data: &schemapb.ValueField_StringData{StringData: "{}"}}
			case "width":
				service.schema.Fields[3].TypeParams = nil
			case "duplicate field":
				service.schema.Fields[2].Name = fieldContent
			case "unknown metric":
				service.metric = entity.MetricType("unknown")
			}
			store, err := NewStore(t.Context(), StoreConfig{Client: nativeClient(t, service), CollectionName: "documents", Space: fixtureSpace})
			if store != nil || !errors.Is(err, ErrSchemaMismatch) {
				t.Fatalf("invalid native schema accepted: %v %v", store, err)
			}
		})
	}
}

func TestExplicitScanChecksAllRowsWithoutMakingWritesEnumerate(t *testing.T) {
	for _, corrupt := range []string{"JSON duplicate", "JSON array", "JSON malformed", "empty ID", "empty text", "infinite vector", "zero cosine vector"} {
		t.Run(corrupt, func(t *testing.T) {
			store, service := indexedStore(t, entity.COSINE, []*document.Document{{ID: "one", Text: "one"}}, nil)
			switch corrupt {
			case "JSON duplicate":
				service.records[0].metadata = `{"x":1,"x":2}`
			case "JSON array":
				service.records[0].metadata = `[]`
			case "JSON malformed":
				service.records[0].metadata = `{`
			case "empty ID":
				service.records[0].id = " "
			case "empty text":
				service.records[0].text = ""
			case "infinite vector":
				service.records[0].vector[0] = float32(math.Inf(1))
			case "zero cosine vector":
				service.records[0].vector = []float32{0, 0}
			}
			response, err := store.QueryByScan(t.Context(), &vectorstore.Query{Space: fixtureSpace, Values: fixtureVector("q"), Options: vectorstore.SearchOptions{Filter: mustPredicate(t, "x == 'absent'")}}, fixtureBudget())
			if err == nil || response != nil || service.searches != 0 {
				t.Fatalf("invalid source hidden: %v %v", response, err)
			}
			reads := service.queries
			if err = store.Upsert(t.Context(), fixtureBatch([]*document.Document{{ID: "two", Text: "clean"}})); err != nil || service.queries != reads || service.writes != 2 {
				t.Fatalf("raw write enumerated or depended on unrelated records: err=%v reads=%d writes=%d", err, service.queries-reads, service.writes)
			}

		})
	}
}

func TestLowScoreDoesNotHideInvalidNativeHits(t *testing.T) {
	for _, corrupt := range []string{"empty ID", "empty text", "bad metadata", "bad score", "NaN", "infinite"} {
		t.Run(corrupt, func(t *testing.T) {
			store, service := indexedStore(t, entity.COSINE, []*document.Document{{ID: "one", Text: "one", Metadata: modeltest.Metadata(t, map[string]int{"x": 1})}}, nil)
			service.searchHook = func(response *milvuspb.SearchResults) {
				rows := response.Results
				rows.Scores[0] = -0.5
				switch corrupt {
				case "empty ID":
					rows.FieldsData[0].GetScalars().GetStringData().Data[0] = ""
				case "empty text":
					rows.FieldsData[1].GetScalars().GetStringData().Data[0] = ""
				case "bad metadata":
					rows.FieldsData[2].GetScalars().GetStringData().Data[0] = "[]"
				case "bad score":
					rows.Scores[0] = -2
				case "NaN":
					rows.Scores[0] = float32(math.NaN())
				case "infinite":
					rows.Scores[0] = float32(math.Inf(1))
				}
			}
			response, err := store.QueryByScan(t.Context(), &vectorstore.Query{Space: fixtureSpace, Values: fixtureVector("q"), Options: vectorstore.SearchOptions{MinScore: 0.8, Filter: mustPredicate(t, "x == 1")}}, fixtureBudget())
			if err == nil || response != nil {
				t.Fatalf("invalid low-score hit hidden: %v %v", response, err)
			}
		})
	}
}

func TestSourcePaginationAndGroupsPreserveLiteralIdentitiesAndRawRank(t *testing.T) {
	var docs []*document.Document
	for position := range 129 {
		text := "first"
		if position == 128 {
			text = "last"
		}
		docs = append(docs, &document.Document{ID: fmt.Sprintf("id_%03d_\"\\🙂", position), Text: text})
	}
	store, service := indexedStore(t, entity.IP, docs, func(text string) []float64 {
		if text == "last" {
			return []float64{1e20, 0}
		}
		return []float64{1e10, 0}
	})
	response, err := store.QueryByScan(t.Context(), &vectorstore.Query{Space: fixtureSpace, Values: fixtureVector("q"), Options: vectorstore.SearchOptions{TopK: 1, Filter: filter.IsNull("absent")}}, fixtureBudget())
	if err != nil || len(response.Results) != 1 || response.Results[0].Document.ID != docs[128].ID {
		t.Fatalf("native rank changed: %v %v", response, err)
	}
	if !slices.Equal(service.groups, []int{128, 1}) {
		t.Fatalf("native identity groups: %v", service.groups)
	}
	if response.Results[0].Score != 1 {
		t.Fatal("fixture did not expose saturated Core scores")
	}
}

func TestUpsertPreparesAllCoordinatesBeforeNativeWrite(t *testing.T) {
	for _, values := range [][]float64{{1}, {math.MaxFloat64, 0}, {math.SmallestNonzeroFloat64, 0}} {
		store, service := nativeStore(t, entity.COSINE)
		batch := fixtureBatch([]*document.Document{{ID: "one", Text: "first"}, {ID: "two", Text: "second"}})
		batch.Records[1].Values = values
		if err := store.Upsert(t.Context(), batch); err == nil || service.writes != 0 {
			t.Fatalf("published an invalid batch: %v", err)
		}
	}
}

func TestUpsertRequiresACompleteNativeReceipt(t *testing.T) {
	for _, test := range []struct {
		name  string
		count int64
		ids   []string
		valid bool
	}{
		{name: "same identities in native order", count: 2, ids: []string{"one", "two"}, valid: true},
		{name: "same identities reordered", count: 2, ids: []string{"two", "one"}, valid: true},
		{name: "short count", count: 1, ids: []string{"one", "two"}},
		{name: "surplus count", count: 3, ids: []string{"one", "two"}},
		{name: "foreign identity", count: 2, ids: []string{"one", "three"}},
		{name: "duplicate identity", count: 2, ids: []string{"one", "one"}},
		{name: "missing identities", count: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, service := nativeStore(t, entity.COSINE)
			service.upsertHook = func(receipt *milvuspb.MutationResult) {
				receipt.UpsertCnt = test.count
				if test.ids == nil {
					receipt.IDs = nil
					return
				}
				receipt.IDs.GetStrId().Data = test.ids
			}
			batch := fixtureBatch([]*document.Document{{ID: "one", Text: "first"}, {ID: "two", Text: "second"}})
			err := store.Upsert(t.Context(), batch)
			if service.writes != 1 {
				t.Fatalf("native writes = %d; want 1", service.writes)
			}
			if test.valid {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			failure, ok := errors.AsType[*vectorstore.WriteError](err)
			if !ok {
				t.Fatalf("write error = %v; want *vectorstore.WriteError", err)
			}
			outcome := failure.Outcome()
			if !slices.Equal(outcome.Unconfirmed, []string{"one", "two"}) ||
				len(outcome.Acknowledged) != 0 || len(outcome.Rejected) != 0 ||
				len(outcome.Unattempted) != 0 || outcome.AcknowledgedCount != nil {
				t.Fatalf("receipt established an outcome: %+v", outcome)
			}
		})
	}
}

func TestNativeCapacitiesAndFailuresAreNotOverridden(t *testing.T) {
	service := newNativeService(entity.IP)
	for _, field := range service.schema.Fields {
		if field.Name == fieldID {
			field.TypeParams[0].Value = "3"
		}
	}
	store, err := NewStore(t.Context(), StoreConfig{Client: nativeClient(t, service), CollectionName: "documents", Space: fixtureSpace})
	if err != nil {
		t.Fatal(err)
	}
	docs := []*document.Document{{ID: "fits", Text: "one"}}
	if err = store.CheckDocuments(t.Context(), fixtureSpace, docs); !errors.Is(err, ErrDocumentIDTooLong) {
		t.Fatalf("document preflight missed the bound ID capacity: %v", err)
	}
	if err = store.Upsert(t.Context(), fixtureBatch(docs)); !errors.Is(err, ErrDocumentIDTooLong) || service.writes != 0 {
		t.Fatalf("native capacity overridden: %v", err)
	}
	if err = store.DeleteIDs(t.Context(), []string{"one", "long"}); err == nil || service.deletions != 0 {
		t.Fatal("invalid late ID deleted prefix")
	}
	if err = store.DeleteIDs(t.Context(), []string{"one", " "}); err == nil || service.deletions != 0 {
		t.Fatal("blank late ID deleted prefix")
	}
	service.nativeError = errors.New("native transport failed")
	response, err := store.Query(t.Context(), &vectorstore.Query{Space: fixtureSpace, Values: fixtureVector("q")})
	if response != nil || err == nil || !strings.Contains(err.Error(), "native transport failed") {
		t.Fatalf("native failure hidden: %v %v", response, err)
	}
}
