//go:build integration

// Package sqlstoretest exercises SQL vector stores against isolated native tables.
package sqlstoretest

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
	"github.com/Tangerg/scope/core/vectorstore/storetest"
	"github.com/Tangerg/scope/vectorstores/protocol/sqlstore"
)

// Fixture binds conformance checks to one test-owned SQL table and its real adapter.
// The test that provisions the table owns its lifetime.
type Fixture struct {
	DB     *sql.DB
	Table  string
	Store  *sqlstore.Store
	Space  vectorstore.SpaceID
	Budget vectorstore.ScanBudget
	Vector func(string) []float64
}

func (f *Fixture) Batch(docs []*document.Document) *vectorstore.Batch {
	batch := &vectorstore.Batch{Space: f.Space, Records: make([]vectorstore.Record, len(docs))}
	for i, doc := range docs {
		batch.Records[i] = vectorstore.Record{Document: doc, Values: f.Vector(doc.Text)}
	}
	return batch
}

func (f *Fixture) Read(ctx context.Context, q *vectorstore.Query) (*vectorstore.SearchResponse, error) {
	if !q.Options.Filter.IsZero() {
		return f.Store.QueryByScan(ctx, q, f.Budget)
	}
	return f.Store.Query(ctx, q)
}

func (f *Fixture) Install(ctx context.Context, docs []*document.Document) error {
	if _, err := f.DB.ExecContext(ctx, "DELETE FROM "+f.Table); err != nil {
		return err
	}
	return f.Store.Upsert(ctx, f.Batch(docs))
}

func (f *Fixture) Search(ctx context.Context, predicate filter.Predicate, limit int) ([]string, error) {
	response, err := f.Read(ctx, &vectorstore.Query{Space: f.Space, Values: f.Vector("filter conformance"), Options: vectorstore.SearchOptions{TopK: limit, Filter: predicate}})
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, hit := range response.Results {
		ids = append(ids, hit.Document.ID)
	}
	return ids, nil
}

func (f *Fixture) IDs(ctx context.Context) ([]string, error) {
	rows, err := f.DB.QueryContext(ctx, "SELECT ID FROM "+f.Table+" ORDER BY ID")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id []byte
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, string(id))
	}
	return ids, rows.Err()
}

func (f *Fixture) deleted(ctx context.Context, docs []*document.Document, predicate filter.Predicate) ([]string, error) {
	if err := f.Store.DeleteMatching(ctx, predicate, f.Budget); err != nil {
		return nil, err
	}
	remaining, err := f.IDs(ctx)
	if err != nil {
		return nil, err
	}
	var deleted []string
	for _, doc := range docs {
		if !slices.Contains(remaining, doc.ID) {
			deleted = append(deleted, doc.ID)
		}
	}
	return deleted, nil
}

func Documents(t *testing.T, values []any) []*document.Document {
	t.Helper()
	docs := make([]*document.Document, len(values))
	for index, value := range values {
		facts, err := metadata.FromValues(map[string]any{"value": value})
		if err != nil {
			t.Fatal(err)
		}
		docs[index] = &document.Document{ID: fmt.Sprintf("doc-%02d", index), Text: "filter conformance", Metadata: facts}
	}
	return docs
}

func Predicate(t *testing.T, source string) filter.Predicate {
	t.Helper()
	predicate, err := filter.Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	return predicate
}

type queryFixture func(context.Context, []*document.Document, filter.Predicate) ([]string, error)

func (f *Fixture) CheckFilters(t *testing.T) {
	t.Helper()
	for _, operation := range []struct {
		name      string
		selectIDs queryFixture
	}{
		{"search", func(ctx context.Context, docs []*document.Document, predicate filter.Predicate) ([]string, error) {
			return f.Search(ctx, predicate, len(docs))
		}},
		{"delete", f.deleted},
	} {
		t.Run(operation.name, func(t *testing.T) {
			query := func(ctx context.Context, docs []*document.Document, predicate filter.Predicate) ([]string, error) {
				if err := f.Install(ctx, docs); err != nil {
					return nil, err
				}
				return operation.selectIDs(ctx, docs, predicate)
			}
			storetest.FilterConformance(t, storetest.FilterConfig{Query: query})
			checkFilterValues(t, query)
			f.checkTypeErrors(t, query)
		})
	}
	t.Run("mismatched_space", func(t *testing.T) {
		q := &vectorstore.Query{Space: "unbound", Values: []float64{1, 0}}
		if r, err := f.Store.Query(t.Context(), q); r != nil || !errors.Is(err, vectorstore.ErrIncompatibleSpace) {
			t.Fatalf("foreign space: %v, %v", r, err)
		}
	})
	docs := Documents(t, []any{7, "7"})
	if err := f.Install(t.Context(), docs); err != nil {
		t.Fatal(err)
	}
	predicate := Predicate(t, `value > 3`)
	if _, err := f.Search(t.Context(), predicate, 1); err == nil {
		t.Fatal("search concealed an invalid row beyond TopK")
	}
	if err := f.Store.DeleteMatching(t.Context(), predicate, f.Budget); err == nil {
		t.Fatal("deletion concealed an invalid row")
	}
	ids, err := f.IDs(t.Context())
	if err != nil || !slices.Equal(ids, []string{docs[0].ID, docs[1].ID}) {
		t.Fatalf("failed deletion changed rows: %v, %v", ids, err)
	}
}

func checkFilterValues(t *testing.T, query queryFixture) {
	t.Helper()
	for _, test := range []struct {
		source string
		values []any
		want   []int
	}{
		{`value == 7`, []any{7, "7", true, []any{7}, map[string]any{}, nil}, []int{0}},
		{`value == true`, []any{true, "true", 1, []any{true}, nil}, []int{0}},
		{`value == 'a'`, []any{"a", json.RawMessage(`"\u0061"`), "A", "a "}, []int{0, 1}},
		{`value has 'a'`, []any{[]any{"a"}, []any{json.RawMessage(`"\u0061"`)}, []any{[]any{"a"}}, "a"}, []int{0, 1}},
		{`value has 9007199254740993`, []any{[]any{int64(9007199254740992)}, []any{int64(9007199254740993)}, []any{[]any{int64(9007199254740993)}}}, []int{1}},
		{`value has true`, []any{[]any{true}, []any{"true"}, []any{1}, []any{[]any{true}}}, []int{0}},
		{`value == 1e-40`, []any{json.Number("1e-40"), json.Number("2e-40"), "1e-40"}, []int{0}},
		{`value in (-9223372036854775808,18446744073709551615,0.1)`, []any{int64(-9223372036854775808), uint64(18446744073709551615), 0.1, "0.1"}, []int{0, 1, 2}},
		{`value < 1e-40`, []any{json.Number("-1e400"), 0, json.Number("9e-41"), json.Number("1e-40"), json.Number("2e-40")}, []int{0, 1, 2}},
		{`value > -1e-40`, []any{json.Number("-2e-40"), json.Number("-1e-40"), json.Number("-9e-41"), 0, json.Number("1e400")}, []int{2, 3, 4}},
		{`value >= 18446744073709551615`, []any{json.Number("18446744073709551614"), json.Number("18446744073709551615"), json.Number("18446744073709551616")}, []int{1, 2}},
		{`value like 'a\\%b'`, []any{`a\pathb`, "apathb", "ab"}, []int{0}},
		{`value like 'a!%b'`, []any{"a!pathb", "apathb", "a!b", "a!!b"}, []int{0, 2, 3}},
		{`value like 'a_b'`, []any{"a\x00b", "ab", "a🙂b", "a\nb"}, []int{0, 2, 3}},
		{`value[0][0] == 1`, []any{[]any{[]any{1}}, []any{1}, 1, map[string]any{"0": []any{1}}}, []int{0}},
		{`not (value[0][0] == 1)`, []any{[]any{[]any{1}}, []any{1}, 1, map[string]any{"0": []any{1}}}, []int{1, 2, 3}},
		{`value['a\\b'] == 'x'`, []any{map[string]any{`a\b`: "x"}, map[string]any{"ab": "x"}}, []int{0}},
		{`value['a"b'] == 'x'`, []any{map[string]any{`a"b`: "x"}, map[string]any{"ab": "x"}}, []int{0}},
		{`value[9223372036854775807] is null`, []any{[]any{"x"}, "x", map[string]any{"9223372036854775807": "x"}}, []int{0, 1, 2}},
	} {
		t.Run(test.source, func(t *testing.T) {
			docs := Documents(t, test.values)
			predicate := Predicate(t, test.source)
			var want []string
			for _, index := range test.want {
				want = append(want, docs[index].ID)
			}
			got, err := query(t.Context(), docs, predicate)
			slices.Sort(got)
			if err != nil || !slices.Equal(got, want) {
				t.Errorf("selected %v, error %v; want %v", got, err, want)
			}
		})
	}
}

func (f *Fixture) checkTypeErrors(t *testing.T, query queryFixture) {
	t.Helper()
	for _, value := range []any{"7", true, []any{7}, map[string]any{"n": 7}, json.Number("1e1000001")} {
		for _, source := range []string{`value > 3`, `not (value > 3)`, `value > 3 or other == 'x'`, `value > 3 and value == 7`, `value == 7 or value > 3`, `value == 7 and value > 3`, `value != 7 or value > 3`, `value like 'a%'`} {
			t.Run(fmt.Sprintf("%T/%s", value, source), func(t *testing.T) {
				docs := Documents(t, []any{value})
				predicate := Predicate(t, source)
				match, expectedErr := filter.Match(predicate, docs[0].Metadata)
				got, err := query(t.Context(), docs, predicate)
				if expectedErr != nil {
					if err == nil || errors.Unwrap(err) == nil || errors.Unwrap(err).Error() != expectedErr.Error() {
						t.Fatalf("error = %v, want wrapped Core error %v", err, expectedErr)
					}
					ids, readErr := f.IDs(t.Context())
					if readErr != nil || !slices.Equal(ids, []string{docs[0].ID}) {
						t.Fatalf("IDs after failure %v, read error %v", ids, readErr)
					}
				} else {
					var want []string
					if match {
						want = []string{docs[0].ID}
					}
					if err != nil || !slices.Equal(got, want) {
						t.Fatalf("selected %v, error %v; want %v", got, err, want)
					}
				}
				if f.DB.Stats().InUse != 0 {
					t.Fatal("filter operation retained a transaction connection")
				}
			})
		}
	}

}

// RankingStatement is the text only a ranking statement carries.
const RankingStatement = " AS distance "

// CheckSnapshot reads through a store whose ranking statement is preceded by
// replaced metadata, which the scan's snapshot must not see.
func (f *Fixture) CheckSnapshot(t *testing.T, interrupted *sqlstore.Store, original *document.Document) {
	t.Helper()
	query := &vectorstore.Query{Space: f.Space, Values: f.Vector("query"), Options: vectorstore.SearchOptions{Filter: Predicate(t, `value > 3`)}}
	response, err := interrupted.QueryByScan(t.Context(), query, f.Budget)
	if err != nil || len(response.Results) != 1 || !response.Results[0].Document.Metadata.Equal(original.Metadata) {
		t.Fatalf("scan ranked another snapshot than it filtered: %#v, %v", response, err)
	}
	if response, err = f.Store.QueryByScan(t.Context(), query, f.Budget); err == nil {
		t.Fatalf("the replacement did not reach the table: %#v", response)
	}
}

func (f *Fixture) CheckDocumentIdentity(t *testing.T) {
	t.Helper()
	var docs []*document.Document
	for _, id := range []string{"a", "A", "a ", "é", "e", "a\x00", "a\x00b"} {
		docs = append(docs, &document.Document{ID: id, Text: "identity " + id})
	}
	if err := f.Install(t.Context(), docs); err != nil {
		t.Fatal(err)
	}
	ids, err := f.IDs(t.Context())
	want := []string{"a", "A", "a ", "é", "e", "a\x00", "a\x00b"}
	slices.Sort(want)
	if err != nil || !slices.Equal(ids, want) {
		t.Fatalf("index aliased document IDs: %v, %v; want %v", ids, err, want)
	}
	if err = f.Store.DeleteIDs(t.Context(), []string{"A"}); err != nil {
		t.Fatal(err)
	}
	ids, err = f.IDs(t.Context())
	want = slices.DeleteFunc(want, func(id string) bool { return id == "A" })
	if err != nil || !slices.Equal(ids, want) {
		t.Fatalf("delete aliased document IDs: %v, %v; want %v", ids, err, want)
	}
}

func (f *Fixture) CheckIDLimit(t *testing.T, limit int) {
	t.Helper()
	docs := []*document.Document{{ID: strings.Repeat("x", limit), Text: "max ID"}, {ID: "empty", Text: "empty metadata", Metadata: metadata.NewMap()}}
	if err := f.Install(t.Context(), docs); err != nil {
		t.Fatal(err)
	}
	response, err := f.Read(t.Context(), &vectorstore.Query{Space: f.Space, Values: f.Vector("round trip"), Options: vectorstore.SearchOptions{TopK: 2}})
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Results) != 2 {
		t.Fatalf("round trip selected %d documents", len(response.Results))
	}
	for _, hit := range response.Results {
		if hit.Document.ID == "empty" && hit.Document.Metadata.IsZero() {
			t.Fatal("empty metadata became nil")
		}
		if hit.Document.ID != "empty" && !hit.Document.Metadata.IsZero() {
			t.Fatal("nil metadata became an object")
		}
	}

	invalid := []*document.Document{{ID: "valid", Text: "valid"}, {ID: strings.Repeat("é", limit/2+1), Text: "too long"}}
	if err = f.Store.Upsert(t.Context(), f.Batch(invalid)); !errors.Is(err, vectorstore.ErrInvalidDocument) {
		t.Fatalf("oversized ID = %v", err)
	}
	ids, err := f.IDs(t.Context())
	want := []string{"empty", docs[0].ID}
	if err != nil || !slices.Equal(ids, want) {
		t.Fatalf("invalid input changed stored rows: %v, %v", ids, err)
	}
}

func (f Fixture) CheckPagedRanking(t *testing.T) {
	t.Helper()
	const count = 1030
	docs := make([]*document.Document, count)
	for index := range docs {
		facts, err := metadata.FromValues(map[string]any{"value": index != 0})
		if err != nil {
			t.Fatal(err)
		}
		docs[index] = &document.Document{ID: fmt.Sprintf("doc-%04d", index), Text: strconv.Itoa(index), Metadata: facts}
	}
	f.Vector = func(text string) []float64 {
		distance := 0
		if index, err := strconv.Atoi(text); err == nil {
			distance = 1000 + index
			switch index {
			case 0:
				distance = 0
			case 1:
				distance = 3
			case 600:
				distance = 2
			case 1029:
				distance = 1
			}
		}
		return []float64{1 + float64(distance), 0}
	}
	if err := f.Install(t.Context(), docs); err != nil {
		t.Fatal(err)
	}
	request := &vectorstore.Query{Space: f.Space, Values: f.Vector("query"), Options: vectorstore.SearchOptions{TopK: 3, Filter: Predicate(t, `value == true`)}}
	response, err := f.Read(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	wantIDs, wantScores := []string{"doc-1029", "doc-0600", "doc-0001"}, []vectorstore.Score{0.5, 1.0 / 3, 0.25}
	if len(response.Results) != len(wantIDs) {
		t.Fatalf("global ranking returned %d results", len(response.Results))
	}
	for index, hit := range response.Results {
		if hit.Document.ID != wantIDs[index] || hit.Score != wantScores[index] {
			t.Fatalf("global result %d = %s/%v, want %s/%v", index, hit.Document.ID, hit.Score, wantIDs[index], wantScores[index])
		}
	}
	request.Options.MinScore = 0.3
	response, err = f.Read(t.Context(), request)
	if err != nil || response == nil || len(response.Results) != 2 || response.Results[0].Document.ID != wantIDs[0] || response.Results[1].Document.ID != wantIDs[1] {
		t.Fatalf("score threshold = %#v, %v", response, err)
	}
	if err = f.Store.DeleteMatching(t.Context(), request.Options.Filter, f.Budget); err != nil {
		t.Fatal(err)
	}
	ids, err := f.IDs(t.Context())
	if err != nil || !slices.Equal(ids, []string{"doc-0000"}) {
		t.Fatalf("paged deletion left %v, %v", ids, err)
	}
}

func (f *Fixture) CheckSourceBudget(t *testing.T, sourceBytesSQL string) {
	t.Helper()
	ctx := t.Context()
	docs := Documents(t, []any{1, 2, 3})
	if err := f.Install(ctx, docs); err != nil {
		t.Fatal(err)
	}
	q := &vectorstore.Query{Space: f.Space, Values: []float64{1, 0}, Options: vectorstore.SearchOptions{Filter: filter.EQ("value", 1)}}
	if res, err := f.Store.Query(ctx, q); res != nil || !errors.Is(err, vectorstore.ErrUnsupportedFilter) {
		t.Fatalf("implicit scan: %v, %v", res, err)
	}
	for _, limit := range []string{"records", "bytes"} {
		budget := f.Budget
		if limit == "records" {
			budget.MaxRecords = 1
		} else {
			budget.MaxBytes = 1
		}
		if res, err := f.Store.QueryByScan(ctx, q, budget); res != nil || !errors.Is(err, vectorstore.ErrScanBudget) {
			t.Fatalf("partial scan %s: %v, %v", limit, res, err)
		}
		if err := f.Store.DeleteMatching(ctx, q.Options.Filter, budget); !errors.Is(err, vectorstore.ErrScanBudget) {
			t.Fatal(err)
		}
	}
	ids, err := f.IDs(ctx)
	if err != nil || len(ids) != len(docs) {
		t.Fatalf("budgeted failure changed source: %v, %v", ids, err)
	}

	budget := f.Budget
	if err := f.DB.QueryRowContext(ctx, sourceBytesSQL).Scan(&budget.MaxBytes); err != nil {
		t.Fatal(err)
	}
	if res, err := f.Store.QueryByScan(ctx, q, budget); err != nil || res == nil || len(res.Results) != 1 {
		t.Fatalf("ranking with exactly one pass of source bytes = %v, %v", res, err)
	}
	short := budget
	short.MaxBytes--
	if err := f.Store.DeleteMatching(ctx, q.Options.Filter, short); !errors.Is(err, vectorstore.ErrScanBudget) {
		t.Fatalf("deletion one byte short of the source: %v", err)
	}
	if ids, err := f.IDs(ctx); err != nil || !slices.Equal(ids, []string{docs[0].ID, docs[1].ID, docs[2].ID}) {
		t.Fatalf("underfunded deletion changed IDs: %v, %v", ids, err)
	}
	if err := f.Store.DeleteMatching(ctx, q.Options.Filter, budget); err != nil {
		t.Fatalf("deletion with exactly one pass of source bytes: %v", err)
	}
	if ids, err := f.IDs(ctx); err != nil || !slices.Equal(ids, []string{docs[1].ID, docs[2].ID}) {
		t.Fatalf("single-pass deletion left IDs %v, %v", ids, err)
	}
}
