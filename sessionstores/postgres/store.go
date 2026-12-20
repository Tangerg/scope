package postgres

import (
	"cmp"
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/session"
)

const (
	DefaultSchemaName       = "public"
	DefaultTableName        = "chat_history"
	conversationTableSuffix = "_conversations"
	turnTableSuffix         = "_turns"
	activeIndexSuffix       = "_active_turn_idx"
)

type StoreConfig struct {
	Pool                  *pgxpool.Pool
	SchemaName            string
	TableName             string
	ConversationTableName string
	InitializeSchema      bool
}

func (s StoreConfig) resolved() StoreConfig {
	s.SchemaName = cmp.Or(s.SchemaName, DefaultSchemaName)
	s.TableName = cmp.Or(s.TableName, DefaultTableName)
	s.ConversationTableName = cmp.Or(s.ConversationTableName, s.TableName+conversationTableSuffix)
	return s
}

func (s StoreConfig) Validate() error {
	effective := s.resolved()
	if effective.Pool == nil {
		return errors.New("postgres: pool is required")
	}
	for _, identifier := range [...]struct{ name, value string }{
		{"schema name", effective.SchemaName},
		{"table name", effective.TableName},
		{"conversation table name", effective.ConversationTableName},
		{"turn table name", effective.TableName + turnTableSuffix},
	} {
		if identifier.value != "" && !validIdentifier(identifier.value) {
			return fmt.Errorf("postgres: %s %q must be a valid unquoted identifier of at most %d bytes", identifier.name, identifier.value, maxIdentifierBytes)
		}
	}
	if effective.InitializeSchema && (!validIdentifier(effective.TableName+activeIndexSuffix) || effective.ConversationTableName == effective.TableName+activeIndexSuffix) {
		return errors.New("postgres: invalid active turn index name")
	}
	if effective.TableName == effective.ConversationTableName || effective.TableName+turnTableSuffix == effective.ConversationTableName {
		return errors.New("postgres: append, conversation and turn tables must be distinct")
	}
	return nil
}

var (
	_ session.ContextStore = (*Store)(nil)
	_ session.RangeReader  = (*Store)(nil)
	_ session.TurnStore    = (*Store)(nil)
	_ session.Store        = (*Store)(nil)
	_ session.Lister       = (*Store)(nil)
)

// The conversation row serializes append and closure across every Store using
// this schema. Receipts survive payload removal, so an acknowledgment loss can
// never turn a retry into a second append.
type Store struct {
	pool                                                                      *pgxpool.Pool
	readSQL                                                                   string
	ensureConversationSQL                                                     string
	lockConversationSQL                                                       string
	receiptSQL                                                                string
	closeSQL                                                                  string
	discardMessagesSQL                                                        string
	listSQL                                                                   string
	revisionSQL, rangeSQL, appendSQL, updateSummarySQL                        string
	loadTurnSQL, activeTurnSQL, insertTurnSQL, finishTurnSQL, discardTurnsSQL string
}

func NewStore(ctx context.Context, config StoreConfig) (*Store, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	config = config.resolved()
	qualified := pgx.Identifier{config.SchemaName, config.TableName}.Sanitize()
	conversations := pgx.Identifier{config.SchemaName, config.ConversationTableName}.Sanitize()
	turns := pgx.Identifier{config.SchemaName, config.TableName + turnTableSuffix}.Sanitize()
	s := &Store{
		pool:                  config.Pool,
		readSQL:               fmt.Sprintf("SELECT a.message_end, a.messages, 0::bigint AS range_start FROM %s AS a JOIN %s AS c USING (conversation_id) WHERE a.conversation_id = $1 AND NOT c.closed ORDER BY a.message_end", qualified, conversations),
		ensureConversationSQL: fmt.Sprintf("INSERT INTO %s (conversation_id, closed) VALUES ($1, false) ON CONFLICT (conversation_id) DO NOTHING", conversations),
		lockConversationSQL:   fmt.Sprintf("SELECT closed FROM %s WHERE conversation_id = $1 FOR UPDATE", conversations),
		receiptSQL:            fmt.Sprintf("SELECT digest FROM %s WHERE conversation_id = $1 AND append_id = $2", qualified),
		closeSQL:              fmt.Sprintf("UPDATE %s SET closed = true, covered = 0, summary = '' WHERE conversation_id = $1", conversations),
		discardMessagesSQL:    fmt.Sprintf("UPDATE %s SET messages = NULL WHERE conversation_id = $1", qualified),
		listSQL:               fmt.Sprintf("SELECT conversation_id FROM %s WHERE NOT closed", conversations),
		revisionSQL:           fmt.Sprintf("SELECT closed, covered, summary, COALESCE((SELECT MAX(message_end) FROM %s WHERE conversation_id = $1), 0) FROM %s WHERE conversation_id = $1", qualified, conversations),
		rangeSQL: fmt.Sprintf(`SELECT message_end, messages,
			(SELECT COALESCE(MAX(message_end), 0) FROM %[1]s WHERE conversation_id = $1 AND message_end <= $2) AS range_start
		FROM %[1]s WHERE conversation_id = $1 AND message_end > $2 AND message_end <=
			(SELECT MIN(message_end) FROM %[1]s WHERE conversation_id = $1 AND message_end >= $3)
		ORDER BY message_end`, qualified),
		appendSQL:        fmt.Sprintf("INSERT INTO %s (conversation_id, append_id, digest, messages, message_end) SELECT $1, $2, $3, $4::text, COALESCE(MAX(message_end), 0) + $5 FROM %s WHERE conversation_id = $1 RETURNING message_end", qualified, qualified),
		updateSummarySQL: fmt.Sprintf("UPDATE %s SET covered = $2, summary = $3 WHERE conversation_id = $1", conversations),
		loadTurnSQL: fmt.Sprintf(`SELECT t.intent, COALESCE(t.history_head, 0), t.history_covered, t.history_summary, a.digest
		FROM %s AS t LEFT JOIN %s AS a ON a.conversation_id = t.conversation_id AND a.message_end = t.completion_end
		WHERE t.conversation_id = $1 AND t.turn_id = $2`, turns, qualified),
		activeTurnSQL:   fmt.Sprintf("SELECT EXISTS (SELECT 1 FROM %s WHERE conversation_id = $1 AND completion_end IS NULL)", turns),
		insertTurnSQL:   fmt.Sprintf("INSERT INTO %s (conversation_id, turn_id, intent, history_head, history_covered, history_summary) VALUES ($1, $2, $3::text, NULLIF($4::bigint, 0), $5, $6)", turns),
		finishTurnSQL:   fmt.Sprintf("UPDATE %s SET completion_end = $3 WHERE conversation_id = $1 AND turn_id = $2 AND completion_end IS NULL", turns),
		discardTurnsSQL: fmt.Sprintf("DELETE FROM %s WHERE conversation_id = $1", turns),
	}
	schemaQuery := fmt.Sprintf("SELECT a.messages, a.message_end, a.append_id, a.digest, c.closed, c.covered, c.summary, t.turn_id, t.intent, t.history_head, t.history_covered, t.history_summary, t.completion_end FROM %s AS a JOIN %s AS c USING (conversation_id) LEFT JOIN %s AS t USING (conversation_id) LIMIT 0", qualified, conversations, turns)
	verify := func(rows pgx.Rows, err error) error {
		if err != nil {
			return fmt.Errorf("postgres: verify session schema: %w", err)
		}
		fields := rows.FieldDescriptions()
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		want := [...]uint32{pgtype.TextOID, pgtype.Int8OID, pgtype.TextOID, pgtype.TextOID, pgtype.BoolOID, pgtype.Int8OID, pgtype.TextOID, pgtype.TextOID, pgtype.TextOID, pgtype.Int8OID, pgtype.Int8OID, pgtype.TextOID, pgtype.Int8OID}
		if len(fields) != len(want) {
			return errors.New("postgres: session schema is missing required columns")
		}
		for i, oid := range want {
			if fields[i].DataTypeOID != oid {
				return fmt.Errorf("postgres: session column %s requires PostgreSQL type OID %d", fields[i].Name, oid)
			}
		}
		return nil
	}
	if !config.InitializeSchema {
		if err := verify(s.pool.Query(ctx, schemaQuery)); err != nil {
			return nil, err
		}
		return s, nil
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for _, statement := range []string{
			fmt.Sprintf("CREATE SCHEMA IF NOT EXISTS %s", pgx.Identifier{config.SchemaName}.Sanitize()),
			fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s (conversation_id TEXT PRIMARY KEY, closed BOOLEAN NOT NULL, covered BIGINT NOT NULL DEFAULT 0, summary TEXT NOT NULL DEFAULT '')", conversations),
			fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s (conversation_id TEXT NOT NULL REFERENCES %s (conversation_id), message_end BIGINT NOT NULL CHECK (message_end > 0), append_id TEXT, digest TEXT NOT NULL CHECK (digest <> ''), messages TEXT, PRIMARY KEY (conversation_id, message_end), UNIQUE (conversation_id, append_id))", qualified, conversations),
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
			)`, turns, conversations, qualified, qualified),
			fmt.Sprintf("CREATE UNIQUE INDEX IF NOT EXISTS %s ON %s (conversation_id) WHERE completion_end IS NULL", pgx.Identifier{config.TableName + activeIndexSuffix}.Sanitize(), turns),
		} {
			if _, err := tx.Exec(ctx, statement); err != nil {
				return fmt.Errorf("postgres: initialize session schema: %w", err)
			}
		}
		return verify(tx.Query(ctx, schemaQuery))
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) lockConversation(ctx context.Context, transaction pgx.Tx, id session.ConversationID) (bool, error) {
	if _, err := transaction.Exec(ctx, s.ensureConversationSQL, id.String()); err != nil {
		return false, err
	}
	var closed bool
	if err := transaction.QueryRow(ctx, s.lockConversationSQL, id.String()).Scan(&closed); err != nil {
		return false, err
	}
	return closed, nil
}

func (s *Store) Append(ctx context.Context, batch session.Batch) (receipt session.Receipt, err error) {
	if err = ctx.Err(); err != nil {
		return receipt, err
	}
	if err = batch.Validate(); err != nil {
		return receipt, err
	}
	transaction, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return receipt, fmt.Errorf("postgres: append: begin transaction: %w", err)
	}
	defer rollbackTx(ctx, transaction, &err)
	expected := batch.Receipt()
	if err = s.lock(ctx, transaction, expected.ConversationID); err != nil {
		return receipt, fmt.Errorf("postgres: append: lock conversation: %w", err)
	}
	var digest string
	err = transaction.QueryRow(ctx, s.receiptSQL, expected.ConversationID.String(), expected.ID.String()).Scan(&digest)
	switch {
	case err == nil:
		if digest != expected.Digest {
			return receipt, session.ErrAppendConflict
		}
		return expected, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return receipt, fmt.Errorf("postgres: append: read receipt: %w", err)
	}
	if err = s.assertIdle(ctx, transaction, expected.ConversationID); err != nil {
		return receipt, err
	}
	if _, err = s.appendTranscript(ctx, transaction, expected.ConversationID, &expected.ID, batch.Transcript()); err != nil {
		return receipt, err
	}
	if err = transaction.Commit(ctx); err != nil {
		return receipt, fmt.Errorf("postgres: append: commit: %w", err)
	}
	return expected, nil
}

func (s *Store) Read(ctx context.Context, conversationID session.ConversationID) ([]chat.Message, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := conversationID.Validate(); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, s.readSQL, conversationID.String())
	if err != nil {
		return nil, fmt.Errorf("postgres: read: query: %w", err)
	}
	return collectMessages(rows, 0, math.MaxInt64)
}

func (s *Store) Clear(ctx context.Context, conversationID session.ConversationID) (err error) {
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = conversationID.Validate(); err != nil {
		return err
	}
	transaction, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("postgres: clear: begin transaction: %w", err)
	}
	defer rollbackTx(ctx, transaction, &err)
	if _, lockErr := s.lockConversation(ctx, transaction, conversationID); lockErr != nil {
		return fmt.Errorf("postgres: clear: lock conversation: %w", lockErr)
	}
	tag, err := transaction.Exec(ctx, s.closeSQL, conversationID.String())
	if err != nil {
		return fmt.Errorf("postgres: clear: close conversation: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("postgres: clear: expected one closed conversation, got %d", tag.RowsAffected())
	}
	if _, err := transaction.Exec(ctx, s.discardTurnsSQL, conversationID); err != nil {
		return err
	}
	if err := transaction.Commit(ctx); err != nil {
		return fmt.Errorf("postgres: clear: commit: %w", err)
	}
	if _, err := s.pool.Exec(ctx, s.discardMessagesSQL, conversationID.String()); err != nil {
		return fmt.Errorf("postgres: clear closed messages: %w", err)
	}
	return nil
}

func (s *Store) Conversations(ctx context.Context) ([]session.ConversationID, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, s.listSQL)
	if err != nil {
		return nil, fmt.Errorf("postgres: list conversations: query: %w", err)
	}
	defer rows.Close()
	ids := []session.ConversationID{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("postgres: list conversations: scan ID: %w", err)
		}
		conversationID := session.ConversationID(id)
		if err := conversationID.Validate(); err != nil {
			return nil, fmt.Errorf("postgres: list conversations: invalid stored ID %q: %w", id, err)
		}
		ids = append(ids, conversationID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("postgres: list conversations: iterate rows: %w", err)
	}
	slices.Sort(ids)
	return ids, nil
}

func rollbackTx(ctx context.Context, tx pgx.Tx, err *error) {
	if rollbackErr := tx.Rollback(ctx); rollbackErr != nil && !errors.Is(rollbackErr, pgx.ErrTxClosed) {
		*err = errors.Join(*err, fmt.Errorf("postgres: roll back transaction: %w", rollbackErr))
	}
}

func (s *Store) appendTranscript(ctx context.Context, tx pgx.Tx, id session.ConversationID, appendID *session.AppendID, transcript session.Transcript) (int64, error) {
	var end int64
	err := tx.QueryRow(ctx, s.appendSQL, id, appendID, transcript.Digest(), transcript.JSON(), int64(transcript.Len())).Scan(&end)
	if err != nil {
		return 0, fmt.Errorf("postgres: append transcript: %w", err)
	}
	return end, nil
}

// Stored bounds select original messages. Raw pages do not depend on a
// valid summary, even when the active view needs repair.
type viewBounds struct {
	revision session.ViewRevision
	summary  string
}

func (s *Store) revision(ctx context.Context, tx pgx.Tx, id session.ConversationID) (viewBounds, error) {
	var head, covered int64
	var closed bool
	var view viewBounds
	err := tx.QueryRow(ctx, s.revisionSQL, id).Scan(&closed, &covered, &view.summary, &head)
	if errors.Is(err, pgx.ErrNoRows) {
		return view, nil
	}
	if err != nil {
		return view, err
	}
	if closed {
		return view, session.ErrConversationClosed
	}
	if covered < 0 || head < covered {
		return view, session.ErrInvalidRange
	}
	view.revision = session.ViewRevision{Head: session.Cursor(head), Covered: session.Cursor(covered)}
	return view, nil
}

func (s *Store) readMessages(ctx context.Context, tx pgx.Tx, id session.ConversationID, after, through session.Cursor) ([]chat.Message, error) {
	if after == through {
		return nil, nil
	}
	rows, err := tx.Query(ctx, s.rangeSQL, id, int64(after), int64(through))
	if err != nil {
		return nil, err
	}
	messages, err := collectMessages(rows, int64(after), int64(through))
	if err != nil {
		return nil, err
	}
	if session.Cursor(len(messages)) != through-after {
		return nil, session.ErrInvalidRange
	}
	return messages, nil
}

// The preceding append ends where this append starts, even for a page that
// begins inside the first returned row. The wire must fill that exact interval.
func collectMessages(rows pgx.Rows, after, through int64) ([]chat.Message, error) {
	defer rows.Close()
	fields := rows.FieldDescriptions()
	if len(fields) != 3 || fields[0].DataTypeOID != pgtype.Int8OID || fields[1].DataTypeOID != pgtype.TextOID || fields[2].DataTypeOID != pgtype.Int8OID {
		return nil, errors.New("postgres: history requires bigint boundaries and canonical text messages")
	}
	messages := []chat.Message{}
	next := after
	for rows.Next() {
		var rangeStart, end int64
		var raw pgtype.DriverBytes
		if err := rows.Scan(&end, &raw, &rangeStart); err != nil {
			return nil, err
		}
		batch, err := session.DecodeMessages(raw)
		if err != nil {
			return nil, err
		}
		start := next
		if next == after {
			start = rangeStart
		}
		if start < 0 || start > next || end <= next || end-start != int64(len(batch)) {
			return nil, session.ErrInvalidRange
		}
		stop := min(end, through)
		messages = append(messages, batch[next-start:stop-start]...)
		next = stop
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return messages, nil
}

func (s *Store) ReadRange(ctx context.Context, id session.ConversationID, query session.Range) (_ session.Page, err error) {
	if validationErr := id.Validate(); validationErr != nil {
		return session.Page{}, validationErr
	}
	if validationErr := query.Validate(); validationErr != nil {
		return session.Page{}, validationErr
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return session.Page{}, err
	}
	defer rollbackTx(ctx, tx, &err)
	view, err := s.revision(ctx, tx, id)
	if err != nil {
		return session.Page{}, err
	}
	head := view.revision.Head
	next, err := query.End(head)
	if err != nil {
		return session.Page{}, err
	}
	messages, err := s.readMessages(ctx, tx, id, query.After, next)
	if err != nil {
		return session.Page{}, err
	}
	return session.Page{Messages: messages, Head: head}, nil
}

func (s *Store) contextView(ctx context.Context, tx pgx.Tx, id session.ConversationID) (session.ContextView, error) {
	view, err := s.revision(ctx, tx, id)
	if err != nil {
		return session.ContextView{}, err
	}
	return s.viewAt(ctx, tx, id, view)
}

func (s *Store) viewAt(ctx context.Context, tx pgx.Tx, id session.ConversationID, bounds viewBounds) (session.ContextView, error) {
	summary, err := session.NewSummary(bounds.revision.Covered, bounds.summary)
	if err != nil {
		return session.ContextView{}, err
	}
	messages, err := s.readMessages(ctx, tx, id, bounds.revision.Covered, bounds.revision.Head)
	if err != nil {
		return session.ContextView{}, err
	}
	view := session.ContextView{Summary: summary, Messages: messages}
	if err := view.ValidateBoundary(); err != nil {
		return session.ContextView{}, err
	}
	return view, nil
}

func (s *Store) View(ctx context.Context, id session.ConversationID) (_ session.ContextView, err error) {
	if validationErr := id.Validate(); validationErr != nil {
		return session.ContextView{}, validationErr
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return session.ContextView{}, err
	}
	defer rollbackTx(ctx, tx, &err)
	return s.contextView(ctx, tx, id)
}

func (s *Store) lock(ctx context.Context, tx pgx.Tx, id session.ConversationID) error {
	closed, err := s.lockConversation(ctx, tx, id)
	if err != nil {
		return err
	}
	if closed {
		return session.ErrConversationClosed
	}
	return nil
}

func (s *Store) Compact(ctx context.Context, id session.ConversationID, expected session.ViewRevision, summary session.Summary) (err error) {
	if validationErr := id.Validate(); validationErr != nil {
		return validationErr
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer rollbackTx(ctx, tx, &err)
	if storageErr := s.lock(ctx, tx, id); storageErr != nil {
		return storageErr
	}
	view, err := s.contextView(ctx, tx, id)
	if err != nil {
		return err
	}
	if err = view.ValidateCompaction(expected, summary); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, s.updateSummarySQL, id, int64(summary.Covered()), summary.Text())
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("postgres: compaction was not recorded")
	}
	return tx.Commit(ctx)
}

func (s *Store) assertIdle(ctx context.Context, tx pgx.Tx, id session.ConversationID) error {
	var active bool
	if err := tx.QueryRow(ctx, s.activeTurnSQL, id).Scan(&active); err != nil {
		return err
	}
	if active {
		return session.ErrTurnInProgress
	}
	return nil
}

// A turn pins its original range and summary. Completion needs only the
// intent, even when the conversation has grown since admission.
type turnRow struct {
	intent session.TurnIntent
	view   viewBounds
	digest string
}

func (s *Store) readTurn(ctx context.Context, tx pgx.Tx, key session.TurnKey) (turnRow, error) {
	var row turnRow
	var wire []byte
	var digest *string
	err := tx.QueryRow(ctx, s.loadTurnSQL, key.Conversation, key.ID).Scan(&wire, &row.view.revision.Head, &row.view.revision.Covered, &row.view.summary, &digest)
	if errors.Is(err, pgx.ErrNoRows) {
		return turnRow{}, session.ErrTurnNotFound
	}
	if err != nil {
		return turnRow{}, err
	}
	if err := jsonv2.Unmarshal(wire, &row.intent, jsonv2.RejectUnknownMembers(true)); err != nil {
		return turnRow{}, err
	}
	if err := row.intent.Validate(); err != nil {
		return turnRow{}, err
	}
	if digest != nil {
		row.digest = *digest
	}
	return row, nil
}

func (s *Store) replay(ctx context.Context, tx pgx.Tx, id session.ConversationID, row turnRow) (session.Turn, error) {
	view, err := s.viewAt(ctx, tx, id, row.view)
	if err != nil {
		return session.Turn{}, err
	}
	return session.Turn{Intent: row.intent, History: view.Prompt(), CompletionDigest: row.digest}, nil
}

func (s *Store) LoadTurn(ctx context.Context, key session.TurnKey) (_ session.Turn, err error) {
	if validationErr := key.Validate(); validationErr != nil {
		return session.Turn{}, validationErr
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return session.Turn{}, err
	}
	defer rollbackTx(ctx, tx, &err)
	if _, checkErr := s.revision(ctx, tx, key.Conversation); checkErr != nil {
		return session.Turn{}, checkErr
	}
	row, err := s.readTurn(ctx, tx, key)
	if err != nil {
		return session.Turn{}, err
	}
	return s.replay(ctx, tx, key.Conversation, row)
}

func (s *Store) BeginTurn(ctx context.Context, key session.TurnKey, intent session.TurnIntent) (_ session.Turn, err error) {
	if validationErr := key.Validate(); validationErr != nil {
		return session.Turn{}, validationErr
	}
	if validationErr := intent.Validate(); validationErr != nil {
		return session.Turn{}, validationErr
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return session.Turn{}, err
	}
	defer rollbackTx(ctx, tx, &err)
	if storageErr := s.lock(ctx, tx, key.Conversation); storageErr != nil {
		return session.Turn{}, storageErr
	}
	previous, err := s.readTurn(ctx, tx, key)
	if err == nil {
		if checkErr := previous.intent.Matches(intent); checkErr != nil {
			return session.Turn{}, checkErr
		}
		return s.replay(ctx, tx, key.Conversation, previous)
	}
	if !errors.Is(err, session.ErrTurnNotFound) {
		return session.Turn{}, err
	}
	if checkErr := s.assertIdle(ctx, tx, key.Conversation); checkErr != nil {
		return session.Turn{}, checkErr
	}
	view, err := s.contextView(ctx, tx, key.Conversation)
	if err != nil {
		return session.Turn{}, err
	}
	wire, err := jsonv2.Marshal(intent)
	if err != nil {
		return session.Turn{}, err
	}
	revision := view.Revision()
	tag, err := tx.Exec(ctx, s.insertTurnSQL, key.Conversation, key.ID, string(wire), int64(revision.Head), int64(revision.Covered), view.Summary.Text())
	if err != nil {
		return session.Turn{}, err
	}
	if tag.RowsAffected() != 1 {
		return session.Turn{}, errors.New("postgres: turn acceptance was not recorded")
	}
	if err := tx.Commit(ctx); err != nil {
		return session.Turn{}, err
	}
	return session.Turn{Intent: intent.Clone(), History: view.Prompt()}, nil
}

func (s *Store) CompleteTurn(ctx context.Context, key session.TurnKey, completion session.TurnCompletion) (err error) {
	if validationErr := key.Validate(); validationErr != nil {
		return validationErr
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer rollbackTx(ctx, tx, &err)
	if storageErr := s.lock(ctx, tx, key.Conversation); storageErr != nil {
		return storageErr
	}
	row, err := s.readTurn(ctx, tx, key)
	if err != nil {
		return err
	}
	transcript, err := completion.TranscriptFor(row.intent)
	if err != nil {
		return err
	}
	if row.digest != "" {
		if row.digest != transcript.Digest() {
			return session.ErrTurnConflict
		}
		return nil
	}
	end, err := s.appendTranscript(ctx, tx, key.Conversation, nil, transcript)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, s.finishTurnSQL, key.Conversation, key.ID, end)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return session.ErrTurnConflict
	}
	return tx.Commit(ctx)
}
