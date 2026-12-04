package sqlstore

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Tangerg/scope/core/vectorstore"
)

// Values are the driver parameters following a row's binary document ID.
// Content and metadata can be native LOBs. Vector is the encoded coordinate array.
type Values struct {
	Content  any
	Metadata any
	Vector   string
}

// Upsert admits and encodes the complete batch before submitting any row.
// A failed execution leaves that row unconfirmed. Cancellation observed between
// executions leaves the next row and its successors unattempted.
func Upsert(ctx context.Context, db *sql.DB, statement string, space vectorstore.SpaceID, batch *vectorstore.Batch, encode func(context.Context, vectorstore.Record) (Values, error)) (err error) {
	if err = batch.ValidateFor(space); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	rows := make([]Values, len(batch.Records))
	for i, record := range batch.Records {
		rows[i], err = encode(ctx, record)
		if err != nil {
			return err
		}
	}
	stmt, err := db.PrepareContext(ctx, statement)
	if err != nil {
		return err
	}
	var acknowledged, attempted int
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
		if err == nil {
			return
		}
		ids := make([]string, len(batch.Records))
		for i, record := range batch.Records {
			ids[i] = record.Document.ID
		}
		outcome := vectorstore.WriteOutcome{Acknowledged: ids[:acknowledged], Unattempted: ids[attempted:]}
		if attempted > acknowledged {
			outcome.Unconfirmed = ids[acknowledged:attempted]
		}
		err = vectorstore.NewWriteError(err, outcome)
	}()
	for i, row := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		attempted++
		if _, err := stmt.ExecContext(ctx, []byte(batch.Records[i].Document.ID), row.Content, row.Metadata, row.Vector); err != nil {
			return err
		}
		acknowledged++
	}
	return nil
}
