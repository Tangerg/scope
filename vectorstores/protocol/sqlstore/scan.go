package sqlstore

import (
	"database/sql"
	"errors"
	"fmt"
	"iter"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

// pageSize bounds the rows of one metadata read, and with them the IDs of one
// ranking or deletion statement.
const pageSize = 512

// scan is one budgeted read of the whole table on a single snapshot.
type scan struct {
	store *Store
	tx    *sql.Tx
	meter *vectorstore.ScanMeter
}

// match is a selected document: its binary ID and the stored metadata the
// predicate read.
type match struct {
	id       []byte
	metadata []byte
}

type page struct {
	matches []match
	lastID  []byte
	rows    int
}

// pages selects the predicate's matches in binary ID order. Each page's cursor
// is closed before it is yielded, so the caller can use the transaction.
func (s *scan) pages(predicate filter.Predicate) iter.Seq2[[]match, error] {
	return func(yield func([]match, error) bool) {
		var lastID []byte
		for {
			current, err := s.read(predicate, lastID)
			if err != nil {
				yield(nil, err)
				return
			}
			if len(current.matches) > 0 && !yield(current.matches, nil) {
				return
			}
			if current.rows < pageSize {
				return
			}
			lastID = current.lastID
		}
	}
}

func (s *scan) read(predicate filter.Predicate, lastID []byte) (result page, err error) {
	args := []any{pageSize}
	if lastID != nil {
		args = []any{lastID, pageSize}
	}
	rows, err := s.tx.QueryContext(s.meter.Context(), s.store.binding.Dialect.page(lastID != nil), args...)
	if err != nil {
		return page{}, fmt.Errorf("%s: read filter metadata: %w", s.store.provider, err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	for rows.Next() {
		var id, metadata []byte
		if err := rows.Scan(&id, &metadata); err != nil {
			return page{}, fmt.Errorf("%s: scan filter metadata: %w", s.store.provider, err)
		}
		if err := s.meter.Charge(int64(len(id) + len(metadata))); err != nil {
			return page{}, err
		}
		var doc document.Document
		if err := doc.UnmarshalStoredMetadata(metadata); err != nil {
			return page{}, fmt.Errorf("%s: decode filter metadata: %w", s.store.provider, err)
		}
		selected, err := filter.Match(predicate, doc.Metadata)
		if err != nil {
			return page{}, fmt.Errorf("%s: evaluate filter: %w", s.store.provider, err)
		}
		if selected {
			result.matches = append(result.matches, match{id: id, metadata: metadata})
		}
		result.lastID, result.rows = id, result.rows+1
	}
	if err := rows.Err(); err != nil {
		return page{}, fmt.Errorf("%s: read filter metadata: %w", s.store.provider, err)
	}
	return result, nil
}

// delete removes one page of matches and requires the database to confirm all
// of them.
func (s *scan) delete(matches []match) error {
	dialect := s.store.binding.Dialect
	args := make([]any, 0, 2*len(matches))
	statement := dialect.delete(len(matches))
	if dialect.ConditionalDelete {
		statement = dialect.deleteUnchanged(len(matches))
	}
	for _, match := range matches {
		args = append(args, match.id)
		if dialect.ConditionalDelete {
			args = append(args, match.metadata)
		}
	}
	result, err := s.tx.ExecContext(s.meter.Context(), statement, args...)
	if err != nil {
		return fmt.Errorf("%s: delete matching documents: %w", s.store.provider, err)
	}
	deleted, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s: read matching deletion count: %w", s.store.provider, err)
	}
	if deleted != int64(len(matches)) {
		return fmt.Errorf("%s: documents changed during filtered deletion: deleted %d of %d", s.store.provider, deleted, len(matches))
	}
	return nil
}
