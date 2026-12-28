package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// sessionSchema names the database objects of a store, quoted for SQL.
type sessionSchema struct {
	name            string
	appends         string
	conversations   string
	turns           string
	activeTurnIndex string
}

func newSessionSchema(config StoreConfig) sessionSchema {
	return sessionSchema{
		name:            pgx.Identifier{config.SchemaName}.Sanitize(),
		appends:         pgx.Identifier{config.SchemaName, config.TableName}.Sanitize(),
		conversations:   pgx.Identifier{config.SchemaName, config.ConversationTableName}.Sanitize(),
		turns:           pgx.Identifier{config.SchemaName, config.TableName + turnTableSuffix}.Sanitize(),
		activeTurnIndex: pgx.Identifier{config.TableName + activeIndexSuffix}.Sanitize(),
	}
}

func (s sessionSchema) initialize(ctx context.Context, pool *pgxpool.Pool) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		for _, statement := range []string{
			fmt.Sprintf("CREATE SCHEMA IF NOT EXISTS %s", s.name),
			fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s (conversation_id TEXT PRIMARY KEY, closed BOOLEAN NOT NULL, covered BIGINT NOT NULL DEFAULT 0, summary TEXT NOT NULL DEFAULT '')", s.conversations),
			fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s (conversation_id TEXT NOT NULL REFERENCES %s (conversation_id), message_end BIGINT NOT NULL CHECK (message_end > 0), append_id TEXT, digest TEXT NOT NULL CHECK (digest <> ''), messages TEXT, PRIMARY KEY (conversation_id, message_end), UNIQUE (conversation_id, append_id))", s.appends, s.conversations),
			fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
				conversation_id TEXT NOT NULL REFERENCES %s (conversation_id),
				turn_id TEXT NOT NULL, intent TEXT NOT NULL,
				history_head BIGINT,
				FOREIGN KEY (conversation_id, history_head) REFERENCES %s (conversation_id, message_end),
				history_covered BIGINT NOT NULL CHECK (history_covered >= 0),
				history_summary TEXT NOT NULL,
				completion_end BIGINT CHECK (completion_end > COALESCE(history_head, 0)),
				UNIQUE (conversation_id, completion_end),
				FOREIGN KEY (conversation_id, completion_end) REFERENCES %s (conversation_id, message_end),
				PRIMARY KEY (conversation_id, turn_id),
				CHECK ((history_covered = 0 AND history_summary = '') OR
				       (history_head IS NOT NULL AND history_covered > 0 AND history_covered < history_head AND history_summary <> ''))
			)`, s.turns, s.conversations, s.appends, s.appends),
			fmt.Sprintf("CREATE UNIQUE INDEX IF NOT EXISTS %s ON %s (conversation_id) WHERE completion_end IS NULL", s.activeTurnIndex, s.turns),
		} {
			if _, err := tx.Exec(ctx, statement); err != nil {
				return err
			}
		}
		return s.verify(ctx, tx)
	})
}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func (s sessionSchema) verify(ctx context.Context, db querier) error {
	required := [...]struct {
		column string
		oid    uint32
	}{
		{"a.messages", pgtype.TextOID},
		{"a.message_end", pgtype.Int8OID},
		{"a.append_id", pgtype.TextOID},
		{"a.digest", pgtype.TextOID},
		{"c.closed", pgtype.BoolOID},
		{"c.covered", pgtype.Int8OID},
		{"c.summary", pgtype.TextOID},
		{"t.turn_id", pgtype.TextOID},
		{"t.intent", pgtype.TextOID},
		{"t.history_head", pgtype.Int8OID},
		{"t.history_covered", pgtype.Int8OID},
		{"t.history_summary", pgtype.TextOID},
		{"t.completion_end", pgtype.Int8OID},
	}
	columns := make([]string, len(required))
	for i, field := range required {
		columns[i] = field.column
	}
	rows, err := db.Query(ctx, fmt.Sprintf("SELECT %s FROM %s AS a JOIN %s AS c USING (conversation_id) LEFT JOIN %s AS t USING (conversation_id) LIMIT 0", strings.Join(columns, ", "), s.appends, s.conversations, s.turns))
	if err != nil {
		return err
	}
	fields := rows.FieldDescriptions()
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(fields) != len(required) {
		return errors.New("required columns are missing")
	}
	for i, field := range required {
		if fields[i].DataTypeOID != field.oid {
			return fmt.Errorf("column %s requires PostgreSQL type OID %d", field.column, field.oid)
		}
	}
	return nil
}
