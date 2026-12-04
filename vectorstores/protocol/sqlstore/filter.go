package sqlstore

import (
	"database/sql"
	"errors"
	"fmt"
	"iter"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

// MatchPages reads an authorized snapshot in binary ID order. Query must
// return at most limit rows strictly after afterID, with binary ID and stored
// JSON metadata columns. Each nonempty page owns its projected matches. Its
// SQL cursor is closed before the caller uses the same transaction for ranking.
func MatchPages[M any](predicate filter.Predicate, query func(afterID []byte, limit int) (*sql.Rows, error), project func(id, metadata []byte) M) iter.Seq2[[]M, error] {
	const pageSize = 512
	return func(yield func([]M, error) bool) {
		var afterID []byte
		for {
			rows, err := query(afterID, pageSize)
			if err != nil {
				yield(nil, fmt.Errorf("read filter metadata: %w", err))
				return
			}
			page, err := readMatches(rows, predicate, project)
			if err != nil {
				yield(nil, err)
				return
			}
			if len(page.matches) > 0 && !yield(page.matches, nil) {
				return
			}
			if page.count < pageSize {
				return
			}
			afterID = page.lastID
		}
	}
}

type matchPage[M any] struct {
	matches []M
	lastID  []byte
	count   int
}

func readMatches[M any](rows *sql.Rows, predicate filter.Predicate, project func(id, metadata []byte) M) (page matchPage[M], err error) {
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	for rows.Next() {
		var id, raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return page, fmt.Errorf("scan filter metadata: %w", err)
		}
		var doc document.Document
		if err := doc.UnmarshalStoredMetadata(raw); err != nil {
			return page, fmt.Errorf("decode filter metadata: %w", err)
		}
		match, err := filter.Match(predicate, doc.Metadata)
		if err != nil {
			return page, fmt.Errorf("evaluate filter: %w", err)
		}
		if match {
			page.matches = append(page.matches, project(id, raw))
		}
		page.lastID, page.count = id, page.count+1
	}
	return page, rows.Err()
}

// DeleteMatches validates the entire bounded scan before the first native
// delete. The caller owns the transaction and commit. Retained pages contain
// only the evidence the adapter needs to delete its matches.
func DeleteMatches[M any](pages iter.Seq2[[]M, error], remove func([]M) error) error {
	var selected [][]M
	for matches, err := range pages {
		if err != nil {
			return err
		}
		if len(matches) > 0 {
			selected = append(selected, matches)
		}
	}
	for _, matches := range selected {
		if err := remove(matches); err != nil {
			return err
		}
	}
	return nil
}
