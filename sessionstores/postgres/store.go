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

type Store struct {
	pool *pgxpool.Pool
	sql  statements
}

func NewStore(ctx context.Context, config StoreConfig) (*Store, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	config = config.resolved()
	schema := newSessionSchema(config)
	if config.InitializeSchema {
		if err := schema.initialize(ctx, config.Pool); err != nil {
			return nil, fmt.Errorf("postgres: initialize session schema: %w", err)
		}
	} else if err := schema.verify(ctx, config.Pool); err != nil {
		return nil, fmt.Errorf("postgres: verify session schema: %w", err)
	}
	return &Store{pool: config.Pool, sql: newStatements(schema)}, nil
}

// nameOperation completes an error of a public method. The helpers of the
// store name only their own step.
func nameOperation(err *error, operation string) {
	if *err != nil {
		*err = fmt.Errorf("postgres: %s: %w", operation, *err)
	}
}

func (s *Store) begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin transaction: %w", err)
	}
	return tx, nil
}

func (s *Store) beginSnapshot(ctx context.Context) (pgx.Tx, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("begin read-only transaction: %w", err)
	}
	return tx, nil
}

func commit(ctx context.Context, tx pgx.Tx) error {
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

func rollbackTx(ctx context.Context, tx pgx.Tx, err *error) {
	if rollbackErr := tx.Rollback(ctx); rollbackErr != nil && !errors.Is(rollbackErr, pgx.ErrTxClosed) {
		*err = errors.Join(*err, fmt.Errorf("roll back transaction: %w", rollbackErr))
	}
}

func (s *Store) lockConversation(ctx context.Context, tx pgx.Tx, id session.ConversationID) (closed bool, err error) {
	if _, err = tx.Exec(ctx, s.sql.ensureConversation, id); err != nil {
		return false, fmt.Errorf("ensure conversation: %w", err)
	}
	if err = tx.QueryRow(ctx, s.sql.lockConversation, id).Scan(&closed); err != nil {
		return false, fmt.Errorf("lock conversation: %w", err)
	}
	return closed, nil
}

func (s *Store) lockOpen(ctx context.Context, tx pgx.Tx, id session.ConversationID) error {
	closed, err := s.lockConversation(ctx, tx, id)
	if err != nil {
		return err
	}
	if closed {
		return session.ErrConversationClosed
	}
	return nil
}

func (s *Store) Append(ctx context.Context, batch session.Batch) (_ session.Receipt, err error) {
	defer nameOperation(&err, "append")
	if err = ctx.Err(); err != nil {
		return session.Receipt{}, err
	}
	if err = batch.Validate(); err != nil {
		return session.Receipt{}, err
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return session.Receipt{}, err
	}
	defer rollbackTx(ctx, tx, &err)
	expected := batch.Receipt()
	if err = s.lockOpen(ctx, tx, expected.ConversationID); err != nil {
		return session.Receipt{}, err
	}
	var digest string
	err = tx.QueryRow(ctx, s.sql.readReceipt, expected.ConversationID, expected.ID).Scan(&digest)
	switch {
	case err == nil:
		if digest != expected.Digest {
			return session.Receipt{}, session.ErrAppendConflict
		}
		return expected, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return session.Receipt{}, fmt.Errorf("read receipt: %w", err)
	}
	if err = s.assertIdle(ctx, tx, expected.ConversationID); err != nil {
		return session.Receipt{}, err
	}
	if _, err = s.appendTranscript(ctx, tx, expected.ConversationID, &expected.ID, batch.Transcript()); err != nil {
		return session.Receipt{}, err
	}
	if err = commit(ctx, tx); err != nil {
		return session.Receipt{}, err
	}
	return expected, nil
}

func (s *Store) Read(ctx context.Context, conversationID session.ConversationID) (_ []chat.Message, err error) {
	defer nameOperation(&err, "read")
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = conversationID.Validate(); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, s.sql.readMessages, conversationID)
	if err != nil {
		return nil, fmt.Errorf("query: %w", err)
	}
	return collectMessages(rows, 0, math.MaxInt64)
}

func (s *Store) Clear(ctx context.Context, conversationID session.ConversationID) (err error) {
	defer nameOperation(&err, "clear")
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = conversationID.Validate(); err != nil {
		return err
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer rollbackTx(ctx, tx, &err)
	if _, err = s.lockConversation(ctx, tx, conversationID); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, s.sql.closeConversation, conversationID)
	if err != nil {
		return fmt.Errorf("close conversation: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("closed %d conversations, want 1", tag.RowsAffected())
	}
	if _, err = tx.Exec(ctx, s.sql.discardTurns, conversationID); err != nil {
		return fmt.Errorf("discard turns: %w", err)
	}
	if err = commit(ctx, tx); err != nil {
		return err
	}
	if _, err = s.pool.Exec(ctx, s.sql.discardMessages, conversationID); err != nil {
		return fmt.Errorf("discard messages: %w", err)
	}
	return nil
}

func (s *Store) Conversations(ctx context.Context) (_ []session.ConversationID, err error) {
	defer nameOperation(&err, "list conversations")
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, s.sql.listConversations)
	if err != nil {
		return nil, fmt.Errorf("query: %w", err)
	}
	defer rows.Close()
	ids := []session.ConversationID{}
	for rows.Next() {
		var id session.ConversationID
		if err = rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan ID: %w", err)
		}
		if err = id.Validate(); err != nil {
			return nil, fmt.Errorf("invalid stored ID %q: %w", id, err)
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate rows: %w", err)
	}
	slices.Sort(ids)
	return ids, nil
}

func (s *Store) appendTranscript(ctx context.Context, tx pgx.Tx, id session.ConversationID, appendID *session.AppendID, transcript session.Transcript) (int64, error) {
	var end int64
	err := tx.QueryRow(ctx, s.sql.appendTranscript, id, appendID, transcript.Digest(), transcript.JSON(), int64(transcript.Len())).Scan(&end)
	if err != nil {
		return 0, fmt.Errorf("append transcript: %w", err)
	}
	return end, nil
}

type viewBounds struct {
	revision session.ViewRevision
	summary  string
}

func (s *Store) revision(ctx context.Context, tx pgx.Tx, id session.ConversationID) (viewBounds, error) {
	var head, covered int64
	var closed bool
	var view viewBounds
	err := tx.QueryRow(ctx, s.sql.readRevision, id).Scan(&closed, &covered, &view.summary, &head)
	if errors.Is(err, pgx.ErrNoRows) {
		return view, nil
	}
	if err != nil {
		return view, fmt.Errorf("read revision: %w", err)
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
	rows, err := tx.Query(ctx, s.sql.readRange, id, int64(after), int64(through))
	if err != nil {
		return nil, fmt.Errorf("read messages: %w", err)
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

func collectMessages(rows pgx.Rows, after, through int64) ([]chat.Message, error) {
	defer rows.Close()
	fields := rows.FieldDescriptions()
	if len(fields) != 3 || fields[0].DataTypeOID != pgtype.Int8OID || fields[1].DataTypeOID != pgtype.TextOID || fields[2].DataTypeOID != pgtype.Int8OID {
		return nil, errors.New("history requires bigint boundaries and canonical text messages")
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
	defer nameOperation(&err, "read range")
	if err = id.Validate(); err != nil {
		return session.Page{}, err
	}
	if err = query.Validate(); err != nil {
		return session.Page{}, err
	}
	tx, err := s.beginSnapshot(ctx)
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
	defer nameOperation(&err, "view")
	if err = id.Validate(); err != nil {
		return session.ContextView{}, err
	}
	tx, err := s.beginSnapshot(ctx)
	if err != nil {
		return session.ContextView{}, err
	}
	defer rollbackTx(ctx, tx, &err)
	return s.contextView(ctx, tx, id)
}

func (s *Store) Compact(ctx context.Context, id session.ConversationID, expected session.ViewRevision, summary session.Summary) (err error) {
	defer nameOperation(&err, "compact")
	if err = id.Validate(); err != nil {
		return err
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer rollbackTx(ctx, tx, &err)
	if err = s.lockOpen(ctx, tx, id); err != nil {
		return err
	}
	view, err := s.contextView(ctx, tx, id)
	if err != nil {
		return err
	}
	if err = view.ValidateCompaction(expected, summary); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, s.sql.updateSummary, id, int64(summary.Covered()), summary.Text())
	if err != nil {
		return fmt.Errorf("update summary: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return errors.New("compaction was not recorded")
	}
	return commit(ctx, tx)
}

func (s *Store) assertIdle(ctx context.Context, tx pgx.Tx, id session.ConversationID) error {
	var active bool
	if err := tx.QueryRow(ctx, s.sql.readActiveTurn, id).Scan(&active); err != nil {
		return fmt.Errorf("read active turn: %w", err)
	}
	if active {
		return session.ErrTurnInProgress
	}
	return nil
}

type turnRow struct {
	intent session.TurnIntent
	view   viewBounds
	digest string
}

func (s *Store) readTurn(ctx context.Context, tx pgx.Tx, key session.TurnKey) (turnRow, error) {
	var row turnRow
	var wire []byte
	var digest *string
	err := tx.QueryRow(ctx, s.sql.readTurn, key.Conversation, key.ID).Scan(&wire, &row.view.revision.Head, &row.view.revision.Covered, &row.view.summary, &digest)
	if errors.Is(err, pgx.ErrNoRows) {
		return turnRow{}, session.ErrTurnNotFound
	}
	if err != nil {
		return turnRow{}, fmt.Errorf("read turn: %w", err)
	}
	if err := jsonv2.Unmarshal(wire, &row.intent); err != nil {
		return turnRow{}, fmt.Errorf("decode turn intent: %w", err)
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
	defer nameOperation(&err, "load turn")
	if err = key.Validate(); err != nil {
		return session.Turn{}, err
	}
	tx, err := s.beginSnapshot(ctx)
	if err != nil {
		return session.Turn{}, err
	}
	defer rollbackTx(ctx, tx, &err)
	if _, err = s.revision(ctx, tx, key.Conversation); err != nil {
		return session.Turn{}, err
	}
	row, err := s.readTurn(ctx, tx, key)
	if err != nil {
		return session.Turn{}, err
	}
	return s.replay(ctx, tx, key.Conversation, row)
}

func (s *Store) BeginTurn(ctx context.Context, key session.TurnKey, intent session.TurnIntent) (_ session.Turn, err error) {
	defer nameOperation(&err, "begin turn")
	if err = key.Validate(); err != nil {
		return session.Turn{}, err
	}
	if err = intent.Validate(); err != nil {
		return session.Turn{}, err
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return session.Turn{}, err
	}
	defer rollbackTx(ctx, tx, &err)
	if err = s.lockOpen(ctx, tx, key.Conversation); err != nil {
		return session.Turn{}, err
	}
	previous, err := s.readTurn(ctx, tx, key)
	if err == nil {
		if err = previous.intent.Matches(intent); err != nil {
			return session.Turn{}, err
		}
		return s.replay(ctx, tx, key.Conversation, previous)
	}
	if !errors.Is(err, session.ErrTurnNotFound) {
		return session.Turn{}, err
	}
	if err = s.assertIdle(ctx, tx, key.Conversation); err != nil {
		return session.Turn{}, err
	}
	view, err := s.contextView(ctx, tx, key.Conversation)
	if err != nil {
		return session.Turn{}, err
	}
	wire, err := jsonv2.Marshal(intent)
	if err != nil {
		return session.Turn{}, fmt.Errorf("encode turn intent: %w", err)
	}
	revision := view.Revision()
	tag, err := tx.Exec(ctx, s.sql.insertTurn, key.Conversation, key.ID, string(wire), int64(revision.Head), int64(revision.Covered), view.Summary.Text())
	if err != nil {
		return session.Turn{}, fmt.Errorf("insert turn: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return session.Turn{}, errors.New("turn acceptance was not recorded")
	}
	if err = commit(ctx, tx); err != nil {
		return session.Turn{}, err
	}
	return session.Turn{Intent: intent, History: view.Prompt()}, nil
}

func (s *Store) CompleteTurn(ctx context.Context, key session.TurnKey, completion session.TurnCompletion) (err error) {
	defer nameOperation(&err, "complete turn")
	if err = key.Validate(); err != nil {
		return err
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer rollbackTx(ctx, tx, &err)
	if err = s.lockOpen(ctx, tx, key.Conversation); err != nil {
		return err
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
	tag, err := tx.Exec(ctx, s.sql.finishTurn, key.Conversation, key.ID, end)
	if err != nil {
		return fmt.Errorf("finish turn: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return session.ErrTurnConflict
	}
	return commit(ctx, tx)
}
