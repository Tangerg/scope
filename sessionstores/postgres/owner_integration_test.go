//go:build integration

package postgres_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Tangerg/scope/core/chat"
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

// A BEFORE trigger can suppress a write without reporting a SQL error.
func suppressWrite(t *testing.T, pool *pgxpool.Pool, table, operation string) {
	t.Helper()
	target := pgx.Identifier{"public", table}.Sanitize()
	fn := pgx.Identifier{"public", table + "_skip"}.Sanitize()
	if _, err := pool.Exec(t.Context(), "CREATE FUNCTION "+fn+"() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NULL; END $$"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
		defer cancel()
		if _, err := pool.Exec(ctx, "DROP FUNCTION "+fn+"() CASCADE"); err != nil {
			t.Error(err)
		}
	})
	if _, err := pool.Exec(t.Context(), "CREATE TRIGGER skip BEFORE "+operation+" ON "+target+" FOR EACH ROW EXECUTE FUNCTION "+fn+"()"); err != nil {
		t.Fatal(err)
	}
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
	window := session.Range{After: 1, Limit: 2}
	page, err := store.ReadRange(t.Context(), id, window)
	if err != nil {
		t.Fatal(err)
	}
	if next, nextErr := page.Next(window); nextErr != nil || next != 3 || page.Head != 4 || len(page.Messages) != 2 || page.Messages[1].Text() != "recent" {
		t.Fatalf("indexed page = %+v, next=%d, %v", page, next, nextErr)
	}
	if err = store.Compact(t.Context(), id, session.ViewRevision{Head: 4}, mustSummary(t, 2, "Prior exchange")); err != nil {
		t.Fatal(err)
	}
	peer, err := postgres.NewStore(t.Context(), postgres.StoreConfig{Pool: pool, TableName: table})
	if err != nil {
		t.Fatal(err)
	}
	keys := []session.TurnKey{{Conversation: id, ID: "early"}, {Conversation: id, ID: "recent"}}
	intents := []session.TurnIntent{
		mustIntent(t, session.TurnConfig{RunRef: "run-one", Binding: "fixture", User: chat.NewUserMessage(chat.NewTextPart("first"))}),
		mustIntent(t, session.TurnConfig{RunRef: "run-two", Binding: "fixture", User: chat.NewUserMessage(chat.NewTextPart("second"))}),
	}
	type attempt struct {
		index int
		turn  session.Turn
		err   error
	}
	results := make(chan attempt, len(intents))
	for index, writer := range []*postgres.Store{store, peer} {
		go func() {
			turn, beginErr := writer.BeginTurn(t.Context(), keys[index], intents[index])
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
	key, intent := keys[winner], intents[winner]
	loaded, err := peer.LoadTurn(t.Context(), key)
	if err != nil || loaded.Intent.Matches(intent) != nil || loaded.CompletionDigest != "" {
		t.Fatalf("resumed turn = %+v, %v", loaded, err)
	}
	completion := session.TurnCompletion{RunRef: intent.RunRef(), Messages: []chat.Message{chat.NewAssistantMessage(chat.NewTextPart("finished"))}}
	for _, writer := range []*postgres.Store{peer, store} {
		if err = writer.CompleteTurn(t.Context(), key, completion); err != nil {
			t.Fatal(err)
		}
	}
	view, err := peer.View(t.Context(), id)
	if input := intent.Config(); err != nil || view.Revision() != (session.ViewRevision{Head: 6, Covered: 2}) || len(view.Messages) != 4 || view.Messages[2].Text() != input.User.Text() {
		t.Fatalf("committed context = %+v, %v", view, err)
	}
	if err = peer.Compact(t.Context(), id, view.Revision(), mustSummary(t, 4, "Updated summary")); err != nil {
		t.Fatal(err)
	}
	retry, err := store.BeginTurn(t.Context(), key, intent)
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := postgres.NewStore(t.Context(), postgres.StoreConfig{Pool: pool, TableName: table})
	if err != nil {
		t.Fatal(err)
	}
	replay, err := reopened.LoadTurn(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	transcript, err := completion.TranscriptFor(intent)
	if err != nil {
		t.Fatal(err)
	}
	for _, turn := range []session.Turn{retry, replay} {
		if turn.CompletionDigest != transcript.Digest() || !reflect.DeepEqual(turn.Input(), loaded.Input()) {
			t.Fatalf("turn changed after compaction: %+v", turn)
		}
	}
	if err := peer.Clear(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if _, err := store.LoadTurn(t.Context(), key); !errors.Is(err, session.ErrConversationClosed) {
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
	if _, err := pool.Exec(t.Context(), "UPDATE "+pgx.Identifier{table}.Sanitize()+" SET messages = $1 WHERE append_id = 'second'", corrupt.Transcript().JSON()); err != nil {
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
			if setErr := message.Metadata.Set("value", test.raw); setErr != nil {
				t.Fatal(setErr)
			}
			message.Parts[0].Metadata = message.Metadata.Clone()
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
			if err != nil || batchErr != nil || restored.Receipt() != batch.Receipt() {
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
	suppressWrite(t, pool, table, "INSERT")
	receipt, err := store.Append(t.Context(), batch)
	if err == nil || receipt != (session.Receipt{}) {
		t.Fatalf("missing acknowledgment accepted: receipt=%+v error=%v", receipt, err)
	}
	messages, err := store.Read(t.Context(), "conversation")
	if err != nil || len(messages) != 0 {
		t.Fatalf("failed batch left a prefix: messages=%v error=%v", messages, err)
	}
}

func TestNativeConstructionRejectsIncompatibleColumnTypes(t *testing.T) {
	pool := nativePool(t)
	for _, test := range []struct{ suffix, column, sqlType string }{
		{"", "messages", "JSONB"},
		{"", "messages", "BYTEA"},
		{"_turns", "intent", "BYTEA"},
	} {
		t.Run(test.column+"/"+test.sqlType, func(t *testing.T) {
			table := nativeTable(t, pool)
			cfg := postgres.StoreConfig{Pool: pool, TableName: table, InitializeSchema: true}
			if _, err := postgres.NewStore(t.Context(), cfg); err != nil {
				t.Fatal(err)
			}
			qualified := pgx.Identifier{"public", table + test.suffix}.Sanitize()
			if _, err := pool.Exec(t.Context(), "ALTER TABLE "+qualified+" ALTER COLUMN "+test.column+" TYPE "+test.sqlType+" USING NULL::"+test.sqlType); err != nil {
				t.Fatal(err)
			}
			for _, initialize := range []bool{false, true} {
				cfg.InitializeSchema = initialize
				if store, err := postgres.NewStore(t.Context(), cfg); err == nil || store != nil {
					t.Fatalf("incompatible schema accepted with initialize=%t: store=%v error=%v", initialize, store, err)
				}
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
	want := []chat.Message{chat.NewUserMessage(chat.NewTextPart("first")), chat.NewAssistantMessage(chat.NewTextPart("second"))}
	batch := newBatch(t, want...)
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
	if err != nil || !reflect.DeepEqual(messages, want) {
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
	key := session.TurnKey{Conversation: "c", ID: "turn"}
	request := mustIntent(t, session.TurnConfig{RunRef: "run", Binding: "program", User: chat.NewUserMessage(chat.NewTextPart("next"))})
	batch, err := session.NewBatch("c", "initial", chat.NewUserMessage(chat.NewTextPart("first")), chat.NewAssistantMessage(chat.NewTextPart("answer")), request.Config().User)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Append(ctx, batch); err != nil {
		t.Fatal(err)
	}
	suppressWrite(t, pool, table+"_turns", "INSERT")
	suppressWrite(t, pool, table+"_conversations", "UPDATE")
	if _, err = store.BeginTurn(ctx, key, request); err == nil {
		t.Fatal("unrecorded turn admitted")
	}
	if _, err = store.LoadTurn(ctx, key); !errors.Is(err, session.ErrTurnNotFound) {
		t.Fatalf("suppressed acceptance: %v", err)
	}
	view, err := store.View(ctx, "c")
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Compact(ctx, "c", view.Revision(), mustSummary(t, 2, "first exchange")); err == nil {
		t.Fatal("unrecorded compaction acknowledged")
	}
	current, err := store.View(ctx, "c")
	if err != nil || current.Revision() != view.Revision() || current.Summary != view.Summary {
		t.Fatalf("failed compaction changed view: %+v, %v", current, err)
	}
}

func TestNativeCompletionCommitsTheTranscriptAndTurnTogether(t *testing.T) {
	ctx := t.Context()
	pool := nativePool(t)
	table := nativeTable(t, pool)
	store, err := postgres.NewStore(ctx, postgres.StoreConfig{Pool: pool, TableName: table, InitializeSchema: true})
	if err != nil {
		t.Fatal(err)
	}
	key := session.TurnKey{Conversation: "c", ID: "first"}
	intent := mustIntent(t, session.TurnConfig{RunRef: "run", Binding: "model", User: chat.NewUserMessage(chat.NewTextPart("request"))})
	if _, err = store.BeginTurn(ctx, key, intent); err != nil {
		t.Fatal(err)
	}
	completion := session.TurnCompletion{RunRef: intent.RunRef(), Messages: []chat.Message{chat.NewAssistantMessage(chat.NewTextPart("answer"))}}
	t.Run("suppressed completion", func(t *testing.T) {
		suppressWrite(t, pool, table+"_turns", "UPDATE")
		if err := store.CompleteTurn(t.Context(), key, completion); !errors.Is(err, session.ErrTurnConflict) {
			t.Fatalf("suppressed completion = %v", err)
		}
		if messages, err := store.Read(t.Context(), key.Conversation); err != nil || len(messages) != 0 {
			t.Fatalf("unconfirmed transcript committed: %v, %v", messages, err)
		}
		if turn, err := store.LoadTurn(t.Context(), key); err != nil || turn.CompletionDigest != "" {
			t.Fatalf("pending turn lost: %+v, %v", turn, err)
		}
	})
	if err := store.CompleteTurn(ctx, key, completion); err != nil {
		t.Fatal(err)
	}
	turns := pgx.Identifier{"public", table + "_turns"}.Sanitize()
	appends := pgx.Identifier{"public", table}.Sanitize()
	var digest string
	err = pool.QueryRow(ctx, "SELECT a.digest FROM "+turns+" AS t JOIN "+appends+" AS a ON a.conversation_id=t.conversation_id AND a.message_end=t.completion_end WHERE a.append_id IS NULL").Scan(&digest)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := store.LoadTurn(ctx, key)
	if err != nil || digest == "" || turn.CompletionDigest != digest {
		t.Fatalf("completion digest = %q, %v, want %q", turn.CompletionDigest, err, digest)
	}
	_, err = pool.Exec(ctx, "DELETE FROM "+appends+" WHERE append_id IS NULL")
	requireReferencedAppend(t, err)
}

func requireReferencedAppend(t *testing.T, err error) {
	t.Helper()
	const foreignKeyViolation = "23503"
	if native, ok := errors.AsType[*pgconn.PgError](err); !ok || native.Code != foreignKeyViolation {
		t.Fatalf("error = %v, want SQLSTATE %s from the reference to the append", err, foreignKeyViolation)
	}
}

func TestNativeContextRejectsAStoredBoundaryInsideAnExchange(t *testing.T) {
	ctx := t.Context()
	pool := nativePool(t)
	table := nativeTable(t, pool)
	store, err := postgres.NewStore(ctx, postgres.StoreConfig{Pool: pool, TableName: table, InitializeSchema: true})
	if err != nil {
		t.Fatal(err)
	}
	user := chat.NewUserMessage(chat.NewTextPart("ask"))
	proposal := chat.NewAssistantMessage(chat.NewToolCallPart(chat.ToolCall{ID: "call", Name: "read"}))
	result := chat.NewToolMessage(chat.ToolResult{ID: "call", Name: "read"})
	batch := newBatch(t, user, proposal, result, user)
	if _, err = store.Append(ctx, batch); err != nil {
		t.Fatal(err)
	}
	intent := mustIntent(t, session.TurnConfig{Binding: "model", RunRef: "run", User: user})
	key := session.TurnKey{Conversation: "conversation", ID: "previous"}
	if _, err = store.BeginTurn(ctx, key, intent); err != nil {
		t.Fatal(err)
	}
	if err = store.CompleteTurn(ctx, key, session.TurnCompletion{RunRef: intent.RunRef()}); err != nil {
		t.Fatal(err)
	}
	turns := pgx.Identifier{"public", table + "_turns"}.Sanitize()
	_, err = pool.Exec(ctx, "UPDATE "+turns+" SET history_head = 2")
	requireReferencedAppend(t, err)
	conversations := pgx.Identifier{"public", table + "_conversations"}.Sanitize()
	if _, err = pool.Exec(ctx, "UPDATE "+conversations+" SET covered = 2, summary = 'old'"); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, "UPDATE "+turns+" SET history_covered = 2, history_summary = 'old'"); err != nil {
		t.Fatal(err)
	}
	if _, err = store.View(ctx, key.Conversation); !errors.Is(err, session.ErrUnsafeCompaction) {
		t.Fatalf("corrupt view: %v", err)
	}
	if _, err = store.LoadTurn(ctx, key); !errors.Is(err, session.ErrUnsafeCompaction) {
		t.Fatalf("corrupt pinned history: %v", err)
	}
	key.ID = "later"
	if _, err = store.BeginTurn(ctx, key, intent); !errors.Is(err, session.ErrUnsafeCompaction) {
		t.Fatalf("admission on corrupt history: %v", err)
	}
	if _, err = store.LoadTurn(ctx, key); !errors.Is(err, session.ErrTurnNotFound) {
		t.Fatalf("corrupt turn was persisted: %v", err)
	}
	page, err := store.ReadRange(ctx, key.Conversation, session.Range{After: 2, Limit: 1})
	if err != nil || !reflect.DeepEqual(page.Messages, []chat.Message{result}) {
		t.Fatalf("originals at boundary: %+v, %v", page, err)
	}
}

func mustIntent(t *testing.T, config session.TurnConfig) session.TurnIntent {
	t.Helper()
	intent, err := session.NewTurnIntent(config)
	if err != nil {
		t.Fatal(err)
	}
	return intent
}
