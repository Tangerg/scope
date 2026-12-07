package postgres_test

import (
	"encoding/hex"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/session"
	"github.com/Tangerg/scope/sessionstores/postgres"
)

func TestManagedContextUsesIndexedRangesAndOneLockedBoundary(t *testing.T) {
	messages := []chat.Message{
		chat.NewUserMessage(chat.NewTextPart("Original constraint")),
		chat.NewAssistantMessage(chat.NewTextPart("Received")),
		chat.NewUserMessage(chat.NewTextPart("Next turn")),
	}
	batch, err := session.NewBatch("view", "sequence", messages...)
	if err != nil {
		t.Fatal(err)
	}
	commands := initializationSteps()
	revision := protocolStep{prefix: "SELECT closed, covered, summary, COALESCE", status: 'T',
		replies: contextProtocolRow([]string{"closed", "covered", "summary", "head"}, []uint32{pgtype.BoolOID, pgtype.Int8OID, pgtype.TextOID, pgtype.Int8OID}, []string{"f", "0", "", "3"})}
	page := protocolStep{prefix: `SELECT message_end, messages, (SELECT COALESCE(MAX(message_end), 0) FROM "public"."chat_history" WHERE conversation_id = 'view' AND message_end <= '1' ) AS range_start FROM "public"."chat_history" WHERE conversation_id = 'view' AND message_end > '1' AND message_end <= (SELECT MIN(message_end) FROM "public"."chat_history" WHERE conversation_id = 'view' AND message_end >= '2' ) ORDER BY message_end`,
		status: 'T', replies: contextProtocolRow([]string{"message_end", "messages", "start"}, []uint32{pgtype.Int8OID, pgtype.ByteaOID, pgtype.Int8OID}, []string{"3", `\x` + hex.EncodeToString(batch.EncodedMessages()), "0"})}
	commands = append(commands, protocolStep{query: "begin isolation level repeatable read read only", status: 'T', replies: commandReply("BEGIN")},
		revision, page, protocolStep{query: "rollback", replies: commandReply("ROLLBACK")})
	full := page
	full.prefix = `SELECT message_end, messages, (SELECT COALESCE(MAX(message_end), 0) FROM "public"."chat_history" WHERE conversation_id = 'view' AND message_end <= '0' ) AS range_start FROM "public"."chat_history" WHERE conversation_id = 'view' AND message_end > '0' AND message_end <= (SELECT MIN(message_end) FROM "public"."chat_history" WHERE conversation_id = 'view' AND message_end >= '3' ) ORDER BY message_end`
	commands = append(commands,
		protocolStep{query: "begin isolation level repeatable read read only", status: 'T', replies: commandReply("BEGIN")},
		revision, full, protocolStep{query: "rollback", replies: commandReply("ROLLBACK")},
		protocolStep{query: "begin", status: 'T', replies: commandReply("BEGIN")},
		protocolStep{prefix: `INSERT INTO "public"."chat_history_conversations"`, status: 'T', replies: commandReply("INSERT 0 0")},
		protocolStep{prefix: `SELECT closed FROM "public"."chat_history_conversations"`, status: 'T', replies: scalarRows("closed", pgtype.BoolOID, "f")},
		revision, full,
		protocolStep{prefix: `UPDATE "public"."chat_history_conversations" SET covered = '2' , summary = 'Earlier exchange'`, status: 'T', replies: commandReply("UPDATE 1")},
		protocolStep{query: "commit", replies: commandReply("COMMIT")},
	)
	pool := protocolPool(t, commands...)
	store, err := postgres.NewStore(t.Context(), postgres.StoreConfig{Pool: pool, InitializeSchema: true})
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.ReadRange(t.Context(), "view", session.Range{After: 1, Limit: 1})
	if err != nil || got.Next != 2 || got.Head != 3 || len(got.Messages) != 1 || got.Messages[0].Text() != "Received" {
		t.Fatalf("range = %+v, %v", got, err)
	}
	view, err := store.View(t.Context(), "view")
	if err != nil || len(view.Messages) != 3 || view.Revision.Head != 3 {
		t.Fatalf("view = %+v, %v", view, err)
	}
	if err := store.Compact(t.Context(), "view", session.Compaction{Expected: view.Revision, Covered: 2, Summary: "Earlier exchange"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.LoadTurn(t.Context(), "view", "bad\x00id"); !errors.Is(err, session.ErrInvalidTurnID) {
		t.Fatalf("invalid turn lookup returned %v", err)
	}
	if _, err := store.View(t.Context(), ""); !errors.Is(err, session.ErrInvalidConversationID) {
		t.Fatal(err)
	}
}

func contextProtocolRow(names []string, oids []uint32, values []string) []pgproto3.BackendMessage {
	fields, row := make([]pgproto3.FieldDescription, len(names)), make([][]byte, len(names))
	for i := range names {
		fields[i] = pgproto3.FieldDescription{Name: []byte(names[i]), DataTypeOID: oids[i], DataTypeSize: -1, TypeModifier: -1}
		row[i] = []byte(values[i])
	}
	return []pgproto3.BackendMessage{&pgproto3.RowDescription{Fields: fields}, &pgproto3.DataRow{Values: row}, &pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")}}
}
