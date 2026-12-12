//go:build integration

package postgres_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/session"
	"github.com/Tangerg/scope/sessionstores/postgres"
)

func nativePool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("SCOPE_SESSION_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("SCOPE_SESSION_POSTGRES_DSN is required")
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func nativeTable(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	table := "history_" + strings.ToLower(rand.Text())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
		defer cancel()
		if _, err := pool.Exec(ctx, "DROP TABLE IF EXISTS "+pgx.Identifier{"public", table + "_turns"}.Sanitize()+"; DROP TABLE IF EXISTS "+pgx.Identifier{"public", table}.Sanitize()+"; DROP TABLE IF EXISTS "+pgx.Identifier{"public", table + "_conversations"}.Sanitize()); err != nil {
			t.Error(err)
		}
	})
	return table
}

func TestNativeSessionReopensWithTheSameRangesAndTurnAdmission(t *testing.T) {
	pool := nativePool(t)
	table := nativeTable(t, pool)
	store, err := postgres.NewStore(t.Context(), postgres.StoreConfig{Pool: pool, TableName: table, InitializeSchema: true})
	if err != nil {
		t.Fatal(err)
	}
	const id session.ConversationID = "conversation"
	for _, turn := range []session.AppendID{"early", "recent"} {
		batch, batchErr := session.NewBatch(id, turn, chat.NewUserMessage(chat.NewTextPart(turn.String())), chat.NewAssistantMessage(chat.NewTextPart("acknowledged")))
		if batchErr != nil {
			t.Fatal(batchErr)
		}
		if _, appendErr := store.Append(t.Context(), batch); appendErr != nil {
			t.Fatal(appendErr)
		}
	}
	store, err = postgres.NewStore(t.Context(), postgres.StoreConfig{Pool: pool, TableName: table, InitializeSchema: false})
	if err != nil {
		t.Fatal(err)
	}
	page, err := store.ReadRange(t.Context(), id, session.Range{After: 1, Limit: 2})
	if err != nil || page.Next != 3 || page.Head != 4 || len(page.Messages) != 2 || page.Messages[1].Text() != "recent" {
		t.Fatalf("indexed page = %+v, %v", page, err)
	}
	if err = store.Compact(t.Context(), id, session.Compaction{Expected: session.ViewRevision{Head: 4}, Covered: 2, Summary: "Prior exchange"}); err != nil {
		t.Fatal(err)
	}
	peer, err := postgres.NewStore(t.Context(), postgres.StoreConfig{Pool: pool, TableName: table})
	if err != nil {
		t.Fatal(err)
	}
	intents := []session.TurnRequest{
		{Conversation: id, ID: "one", RunRef: "run-one", Binding: "fixture", User: chat.NewUserMessage(chat.NewTextPart("first"))},
		{Conversation: id, ID: "two", RunRef: "run-two", Binding: "fixture", User: chat.NewUserMessage(chat.NewTextPart("second"))},
	}
	type attempt struct {
		index int
		turn  session.Turn
		err   error
	}
	results := make(chan attempt, len(intents))
	for index, writer := range []*postgres.Store{store, peer} {
		go func() {
			turn, beginErr := writer.BeginTurn(t.Context(), intents[index])
			results <- attempt{index, turn, beginErr}
		}()
	}
	winner := -1
	for range intents {
		result := <-results
		switch {
		case result.err == nil && winner == -1:
			winner = result.index
			if len(result.turn.Input().Messages) != 4 || result.turn.Input().Messages[1].Text() != "recent" {
				t.Fatalf("input snapshot = %+v", result.turn.Input())
			}
		case errors.Is(result.err, session.ErrTurnInProgress):
		default:
			t.Fatalf("concurrent admission = %+v", result)
		}
	}
	if winner < 0 {
		t.Fatal("no admitted turn")
	}
	intent := intents[winner]
	loaded, err := peer.LoadTurn(t.Context(), id, intent.ID)
	if err != nil || loaded.Matches(intent) != nil || loaded.CompletionDigest != "" {
		t.Fatalf("resumed turn = %+v, %v", loaded, err)
	}
	completion := session.TurnCompletion{Conversation: id, ID: intent.ID, RunRef: intent.RunRef, Messages: []chat.Message{chat.NewAssistantMessage(chat.NewTextPart("finished"))}}
	for _, writer := range []*postgres.Store{peer, store} {
		if err = writer.CompleteTurn(t.Context(), completion); err != nil {
			t.Fatal(err)
		}
	}
	view, err := peer.View(t.Context(), id)
	if err != nil || view.Revision != (session.ViewRevision{Head: 6, Covered: 2}) || len(view.Messages) != 4 || view.Messages[2].Text() != intent.User.Text() {
		t.Fatalf("committed context = %+v, %v", view, err)
	}
	if err = peer.Compact(t.Context(), id, session.Compaction{Expected: view.Revision, Covered: 4, Summary: "Updated summary"}); err != nil {
		t.Fatal(err)
	}
	retry, err := store.BeginTurn(t.Context(), intent)
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := postgres.NewStore(t.Context(), postgres.StoreConfig{Pool: pool, TableName: table})
	if err != nil {
		t.Fatal(err)
	}
	replay, err := reopened.LoadTurn(t.Context(), id, intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, turn := range []session.Turn{retry, replay} {
		if turn.CompletionDigest == "" || !reflect.DeepEqual(turn.Input(), loaded.Input()) {
			t.Fatalf("turn changed after compaction: %+v", turn)
		}
	}
	if err := peer.Clear(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if _, err := store.LoadTurn(t.Context(), id, intent.ID); !errors.Is(err, session.ErrConversationClosed) {
		t.Fatalf("closed turn = %v", err)
	}
}

func TestNativeRangeRejectsOverlappingBatches(t *testing.T) {
	pool := nativePool(t)
	table := nativeTable(t, pool)
	store, err := postgres.NewStore(t.Context(), postgres.StoreConfig{Pool: pool, TableName: table, InitializeSchema: true})
	if err != nil {
		t.Fatal(err)
	}
	user := chat.NewUserMessage(chat.NewTextPart("question"))
	reply := chat.NewAssistantMessage(chat.NewTextPart("answer"))
	for _, key := range []session.AppendID{"first", "second"} {
		batch, batchErr := session.NewBatch("overlap", key, user, reply)
		if batchErr != nil {
			t.Fatal(batchErr)
		}
		if _, appendErr := store.Append(t.Context(), batch); appendErr != nil {
			t.Fatal(appendErr)
		}
	}
	corrupt, err := session.NewBatch("overlap", "second", reply, user, reply)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), "UPDATE "+pgx.Identifier{table}.Sanitize()+" SET messages = $1 WHERE append_id = 'second'", []byte(corrupt.EncodedMessages())); err != nil {
		t.Fatal(err)
	}
	if _, err := store.View(t.Context(), "overlap"); !errors.Is(err, session.ErrInvalidRange) {
		t.Errorf("overlapping view returned %v", err)
	}
	if _, err := store.ReadRange(t.Context(), "overlap", session.Range{After: 1, Limit: 3}); !errors.Is(err, session.ErrInvalidRange) {
		t.Errorf("overlapping page returned %v", err)
	}
	if _, err := store.Read(t.Context(), "overlap"); !errors.Is(err, session.ErrInvalidRange) {
		t.Errorf("overlapping transcript returned %v", err)
	}
	if _, err := store.ReadRange(t.Context(), "overlap", session.Range{After: 2, Limit: 1}); !errors.Is(err, session.ErrInvalidRange) {
		t.Errorf("page starting at the conflicting boundary returned %v", err)
	}
}

func TestNativeCanonicalMessageWire(t *testing.T) {
	for _, test := range []struct {
		name string
		raw  json.RawMessage
		text string
	}{
		{name: "number_spelling", raw: json.RawMessage(`{"n":1e3,"exact":9007199254740993}`), text: "hello"},
		{name: "unbounded_number", raw: json.RawMessage(`1e1000000`), text: "hello"},
		{name: "nul_metadata", raw: json.RawMessage(`"\u0000"`), text: "hello"},
		{name: "nul_text", raw: json.RawMessage(`{}`), text: "hello\x00world"},
	} {
		t.Run(test.name, func(t *testing.T) {
			pool := nativePool(t)
			store, err := postgres.NewStore(t.Context(), postgres.StoreConfig{Pool: pool, TableName: nativeTable(t, pool), InitializeSchema: true})
			if err != nil {
				t.Fatal(err)
			}
			message := chat.NewUserMessage(chat.NewTextPart(test.text))
			message.Metadata = metadata.Map{"value": test.raw}
			message.Parts[0].Metadata = metadata.Map{"value": test.raw}
			if validationErr := message.Validate(); validationErr != nil {
				t.Fatal(validationErr)
			}
			batch := newBatch(t, message)
			receipt, err := store.Append(t.Context(), batch)
			if err != nil || receipt.ValidateFor(batch) != nil {
				t.Fatalf("canonical write: receipt=%+v error=%v", receipt, err)
			}
			messages, err := store.Read(t.Context(), session.ConversationID("conversation"))
			restored, batchErr := session.NewBatch("conversation", "append", messages...)
			if err != nil || batchErr != nil || restored.Digest() != batch.Digest() {
				t.Fatalf("canonical round trip: messages=%+v error=%v, want=%+v", messages, err, message)
			}
		})
	}
}

func TestNativeAppendRequiresItsInsertAcknowledgment(t *testing.T) {
	pool := nativePool(t)
	table := nativeTable(t, pool)
	store, err := postgres.NewStore(t.Context(), postgres.StoreConfig{Pool: pool, TableName: table, InitializeSchema: true})
	if err != nil {
		t.Fatal(err)
	}
	first := chat.NewUserMessage(chat.NewTextPart("first"))
	skipped := chat.NewUserMessage(chat.NewTextPart("skipped"))
	batch := newBatch(t, first, skipped)
	raw := batch.EncodedMessages()
	qualified := pgx.Identifier{"public", table}.Sanitize()
	function := pgx.Identifier{"public", table + "_skip"}.Sanitize()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
		defer cancel()
		if _, cleanupErr := pool.Exec(ctx, "DROP TABLE IF EXISTS "+qualified+"; DROP FUNCTION IF EXISTS "+function+"()"); cleanupErr != nil {
			t.Error(cleanupErr)
		}
	})
	statement := "CREATE FUNCTION " + function + "() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.messages = decode('" + hex.EncodeToString(raw) + "', 'hex') THEN RETURN NULL; END IF; RETURN NEW; END $$; " +
		"CREATE TRIGGER skip_message BEFORE INSERT ON " + qualified + " FOR EACH ROW EXECUTE FUNCTION " + function + "()"
	if _, execErr := pool.Exec(t.Context(), statement); execErr != nil {
		t.Fatal(execErr)
	}
	receipt, err := store.Append(t.Context(), batch)
	if err == nil || receipt != (session.Receipt{}) {
		t.Fatalf("missing acknowledgment accepted: receipt=%+v error=%v", receipt, err)
	}
	messages, err := store.Read(t.Context(), "conversation")
	if err != nil || len(messages) != 0 {
		t.Fatalf("failed batch left a prefix: messages=%v error=%v", messages, err)
	}
}

func TestNativeConstructionRejectsJSONB(t *testing.T) {
	for _, initialize := range []bool{false, true} {
		t.Run(fmt.Sprint(initialize), func(t *testing.T) {
			pool := nativePool(t)
			table := nativeTable(t, pool)
			qualified := pgx.Identifier{"public", table}.Sanitize()
			if _, err := pool.Exec(t.Context(), "CREATE TABLE "+pgx.Identifier{"public", table + "_conversations"}.Sanitize()+" (conversation_id TEXT PRIMARY KEY, closed BOOLEAN NOT NULL); CREATE TABLE "+qualified+" (seq BIGSERIAL PRIMARY KEY, conversation_id TEXT NOT NULL, append_id TEXT NOT NULL, digest TEXT NOT NULL, messages JSONB)"); err != nil {
				t.Fatal(err)
			}
			store, err := postgres.NewStore(t.Context(), postgres.StoreConfig{Pool: pool, TableName: table, InitializeSchema: initialize})
			if err == nil || store != nil {
				t.Fatalf("JSONB schema accepted: store=%v error=%v", store, err)
			}
		})
	}
}

func TestNativeAppendRetriesAndClosureAcrossStoreInstances(t *testing.T) {
	pool := nativePool(t)
	table := nativeTable(t, pool)
	first, err := postgres.NewStore(t.Context(), postgres.StoreConfig{Pool: pool, TableName: table, InitializeSchema: true})
	if err != nil {
		t.Fatal(err)
	}
	second, err := postgres.NewStore(t.Context(), postgres.StoreConfig{Pool: pool, TableName: table})
	if err != nil {
		t.Fatal(err)
	}
	batch := newBatch(t, chat.NewUserMessage(chat.NewTextPart("first")), chat.NewAssistantMessage(chat.NewTextPart("second")))
	var group sync.WaitGroup
	for _, store := range []*postgres.Store{first, second} {
		group.Go(func() {
			receipt, appendErr := store.Append(t.Context(), batch)
			if appendErr != nil || receipt.ValidateFor(batch) != nil {
				t.Errorf("concurrent append: receipt=%+v error=%v", receipt, appendErr)
			}
		})
	}
	group.Wait()
	messages, err := first.Read(t.Context(), "conversation")
	if err != nil || !reflect.DeepEqual(messages, batch.Messages()) {
		t.Fatalf("dedup/order: messages=%v error=%v", messages, err)
	}
	changed := newBatch(t, chat.NewUserMessage(chat.NewTextPart("different")))
	if _, err = second.Append(t.Context(), changed); !errors.Is(err, session.ErrAppendConflict) {
		t.Fatalf("identity reused: %v", err)
	}
	if err = first.Clear(t.Context(), "conversation"); err != nil {
		t.Fatal(err)
	}
	if _, err = second.Append(t.Context(), batch); !errors.Is(err, session.ErrConversationClosed) {
		t.Fatalf("closed retry accepted: %v", err)
	}
	if messages, err = second.Read(t.Context(), "conversation"); err != nil || messages == nil || len(messages) != 0 {
		t.Fatalf("closed read: %v, %v", messages, err)
	}
	if ids, listErr := second.Conversations(t.Context()); listErr != nil || ids == nil || len(ids) != 0 {
		t.Fatalf("closed listing: %v, %v", ids, listErr)
	}
	if err = first.Clear(t.Context(), "unknown"); err != nil {
		t.Fatal(err)
	}
	unknown, err := session.NewBatch("unknown", "append", chat.NewUserMessage(chat.NewTextPart("later")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = second.Append(t.Context(), unknown); !errors.Is(err, session.ErrConversationClosed) {
		t.Fatalf("unknown identity reopened: %v", err)
	}
}

func TestNativeSessionRequiresAdmissionAndCompactionAcknowledgments(t *testing.T) {
	pool := nativePool(t)
	table := nativeTable(t, pool)
	ctx := t.Context()
	store, err := postgres.NewStore(ctx, postgres.StoreConfig{Pool: pool, TableName: table, InitializeSchema: true})
	if err != nil {
		t.Fatal(err)
	}
	request := session.TurnRequest{Conversation: "c", ID: "turn", RunRef: "run", Binding: "program", User: chat.NewUserMessage(chat.NewTextPart("next"))}
	batch, err := session.NewBatch("c", "initial", chat.NewUserMessage(chat.NewTextPart("first")), chat.NewAssistantMessage(chat.NewTextPart("answer")), request.User)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Append(ctx, batch); err != nil {
		t.Fatal(err)
	}
	// BEFORE triggers may suppress a write without reporting a SQL error.
	fn := pgx.Identifier{"public", table + "_skip"}.Sanitize()
	if _, err = pool.Exec(ctx, "CREATE FUNCTION "+fn+"() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NULL; END $$"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, dropErr := pool.Exec(context.WithoutCancel(ctx), "DROP FUNCTION "+fn+"() CASCADE"); dropErr != nil {
			t.Error(dropErr)
		}
	})
	for _, edit := range []struct{ operation, suffix string }{{"INSERT", "_turns"}, {"UPDATE", "_conversations"}} {
		target := pgx.Identifier{"public", table + edit.suffix}.Sanitize()
		if _, err = pool.Exec(ctx, "CREATE TRIGGER skip BEFORE "+edit.operation+" ON "+target+" FOR EACH ROW EXECUTE FUNCTION "+fn+"()"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = store.BeginTurn(ctx, request); err == nil {
		t.Fatal("unrecorded turn admitted")
	}
	if _, err = store.LoadTurn(ctx, "c", "turn"); !errors.Is(err, session.ErrTurnNotFound) {
		t.Fatalf("suppressed acceptance: %v", err)
	}
	view, err := store.View(ctx, "c")
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Compact(ctx, "c", session.Compaction{Expected: view.Revision, Covered: 2, Summary: "first exchange"}); err == nil {
		t.Fatal("unrecorded compaction acknowledged")
	}
	current, err := store.View(ctx, "c")
	if err != nil || current.Revision != view.Revision || current.Summary != view.Summary {
		t.Fatalf("failed compaction changed view: %+v, %v", current, err)
	}
}
