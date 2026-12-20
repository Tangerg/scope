package sqlstore_test

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
	"github.com/Tangerg/scope/vectorstores/protocol/sqlstore"
)

type metadataRows struct {
	values   [][]driver.Value
	closed   bool
	closeErr error
}

func (*metadataRows) Columns() []string { return []string{"id", "metadata"} }
func (m *metadataRows) Close() error    { m.closed = true; return m.closeErr }

func (m *metadataRows) Next(dest []driver.Value) error {
	if len(m.values) == 0 {
		return io.EOF
	}
	copy(dest, m.values[0])
	m.values = m.values[1:]
	return nil
}

func TestDeleteValidatesEveryPageBeforeFirstWrite(t *testing.T) {
	for _, scenario := range []string{"complete", "no matches on first page", "late query error", "late malformed metadata", "scan and close error", "invalid predicate", "delete error", "stop after first page"} {
		t.Run(scenario, func(t *testing.T) {
			conn := &connection{}
			db := sql.OpenDB(connector{conn: conn})
			t.Cleanup(func() { _ = db.Close() })
			nativeErr := errors.New("native error")
			predicate := filter.EQ("keep", true)
			if scenario == "invalid predicate" {
				predicate = filter.EQ("", true)
			}
			var reads, writes int
			var last string
			var rows *metadataRows
			query := func(after []byte, limit int) (*sql.Rows, error) {
				if string(after) != last || rows != nil && !rows.closed {
					t.Fatalf("queried after %q with prior cursor open or last ID %q", after, last)
				}
				reads++
				rows = &metadataRows{}
				if reads == 1 {
					for i := range limit {
						last = fmt.Sprintf("id-%04d", i)
						rows.values = append(rows.values, []driver.Value{last, `{}`})
					}
					if scenario != "no matches on first page" {
						rows.values[0][1] = `{"keep":true}`
					}
				} else {
					rows.values = [][]driver.Value{{"tail", `{"keep":true}`}}
					switch scenario {
					case "late query error":
						return nil, nativeErr
					case "late malformed metadata":
						rows.values[0][1] = `{`
					case "scan and close error":
						rows.values[0][0], rows.closeErr = struct{}{}, nativeErr
					}
				}
				conn.rows = rows
				return db.QueryContext(t.Context(), "metadata page")
			}
			pages := sqlstore.MatchPages(predicate, query, func(id, raw []byte) string { return string(id) + string(raw) })
			if scenario == "stop after first page" {
				for matches, err := range pages {
					if err != nil || len(matches) != 1 {
						t.Fatalf("first page = %v, %v", matches, err)
					}
					break
				}
				if reads != 1 || !rows.closed {
					t.Fatalf("stopped after %d reads, cursor closed=%t", reads, rows.closed)
				}
				return
			}
			var deleted []string
			err := sqlstore.DeleteMatches(pages, func(matches []string) error {
				if reads != 2 || !rows.closed || len(matches) != 1 {
					t.Fatalf("delete before completed scan: reads=%d matches=%v", reads, matches)
				}
				writes++
				deleted = append(deleted, matches...)
				if scenario == "delete error" {
					return nativeErr
				}
				return nil
			})
			switch scenario {
			case "complete", "no matches on first page":
				want := []string{`id-0000{"keep":true}`, `tail{"keep":true}`}
				if scenario == "no matches on first page" {
					want = want[1:]
				}
				if err != nil || !slices.Equal(deleted, want) {
					t.Fatalf("deleted %v, want %v: %v", deleted, want, err)
				}
			case "delete error":
				if writes != 1 || !errors.Is(err, nativeErr) {
					t.Fatalf("native delete failure: writes=%d, err=%v", writes, err)
				}
			default:
				if err == nil || writes != 0 || scenario != "late query error" && !rows.closed {
					t.Fatalf("failed scan: writes=%d, err=%v", writes, err)
				}
				if scenario == "scan and close error" && (!errors.Is(err, nativeErr) || !strings.Contains(err.Error(), "scan filter metadata")) {
					t.Fatalf("lost scan or close error: %v", err)
				}
			}
		})
	}
}

func TestMergeNearestRetainsNativeDistanceAndBinaryTieOrder(t *testing.T) {
	candidate := func(id string, distance float64) sqlstore.Ranked {
		return sqlstore.Ranked{Result: vectorstore.SearchResult{Document: &document.Document{ID: id}}, Distance: distance}
	}
	a, b, c := candidate("A", 1), candidate("a", 1), candidate("first", 0)
	got := sqlstore.MergeNearest([]sqlstore.Ranked{b}, []sqlstore.Ranked{a, c}, 2)
	if !slices.Equal(got, []sqlstore.Ranked{c, a}) {
		t.Fatalf("top two across pages: %v", got)
	}
	for _, discarded := range got[len(got):cap(got)] {
		if discarded.Result.Document != nil {
			t.Fatal("retained a discarded document between pages")
		}
	}
}
