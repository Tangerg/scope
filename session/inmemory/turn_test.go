package inmemory_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/session"
	"github.com/Tangerg/scope/session/inmemory"
)

func TestTurnRetryUsesCanonicalIntent(t *testing.T) {
	store := new(inmemory.Store)
	key := session.TurnKey{Conversation: "c", ID: "turn"}
	config := session.TurnConfig{RunRef: "run", Binding: "model", User: chat.NewUserMessage(chat.NewTextPart("Question"))}
	for _, trial := range []struct {
		state string
		want  error
	}{
		{`{"z":9007199254740993,"a":1}`, nil},
		{`{ "a": 1, "z": 9007199254740993 }`, nil},
		{`{"a":1,"z":9007199254740992}`, session.ErrTurnConflict},
		{`{"a":1.0,"z":9007199254740993}`, session.ErrTurnConflict},
	} {
		if err := config.Options.Extensions.Set("model/state", json.RawMessage(trial.state)); err != nil {
			t.Fatal(err)
		}
		if _, err := store.BeginTurn(t.Context(), key, mustIntent(t, config)); !errors.Is(err, trial.want) {
			t.Errorf("retry with %s returned %v", trial.state, err)
		}
	}
}

func TestOneManagedTurnOwnsTheSlotAndFrozenInput(t *testing.T) {
	store := new(inmemory.Store)
	ctx := t.Context()
	key := session.TurnKey{Conversation: "c", ID: "stable"}
	request := mustIntent(t, session.TurnConfig{RunRef: "run", Binding: "program",
		System: []chat.Message{chat.NewSystemMessage("Use the approved policy.")}, User: chat.NewUserMessage(chat.NewTextPart("Question"))})
	completion := session.TurnCompletion{RunRef: "run", Messages: []chat.Message{chat.NewAssistantMessage(chat.NewTextPart("Answer"))}}
	if completionErr := store.CompleteTurn(ctx, key, completion); !errors.Is(completionErr, session.ErrTurnNotFound) {
		t.Fatalf("unadmitted completion = %v", completionErr)
	}
	first, err := store.BeginTurn(ctx, key, request)
	if err != nil {
		t.Fatal(err)
	}
	first.Input().Messages[0] = chat.NewSystemMessage("Changed")
	var readers sync.WaitGroup
	for range 8 {
		readers.Go(func() {
			repeated, repeatErr := store.BeginTurn(ctx, key, request)
			if repeatErr != nil || repeated.Intent.RunRef() != "run" || repeated.Input().Messages[0].Text() != "Use the approved policy." {
				t.Errorf("repeated acceptance = %+v, %v", repeated, repeatErr)
			}
		})
	}
	readers.Wait()
	config := request.Config()
	config.User = chat.NewUserMessage(chat.NewTextPart("Different"))
	changed := mustIntent(t, config)
	if _, conflict := store.BeginTurn(ctx, key, changed); !errors.Is(conflict, session.ErrTurnConflict) {
		t.Fatalf("changed intent = %v", conflict)
	}
	next := key
	next.ID = "new"
	if _, busy := store.BeginTurn(ctx, next, changed); !errors.Is(busy, session.ErrTurnInProgress) {
		t.Fatalf("parallel admission = %v", busy)
	}
	batch, err := session.NewBatch("c", "direct", config.User)
	if err != nil {
		t.Fatal(err)
	}
	if _, busy := store.Append(ctx, batch); !errors.Is(busy, session.ErrTurnInProgress) {
		t.Fatalf("concurrent append = %v", busy)
	}
	wrong := completion
	wrong.RunRef = "another-run"
	if conflict := store.CompleteTurn(ctx, key, wrong); !errors.Is(conflict, session.ErrTurnConflict) {
		t.Fatalf("foreign completion = %v", conflict)
	}
	for range 2 {
		if completeErr := store.CompleteTurn(ctx, key, completion); completeErr != nil {
			t.Fatal(completeErr)
		}
	}
	wrong = completion
	wrong.Messages = nil
	if conflict := store.CompleteTurn(ctx, key, wrong); !errors.Is(conflict, session.ErrTurnConflict) {
		t.Fatalf("changed completion = %v", conflict)
	}
	got, err := store.LoadTurn(ctx, key)
	if input := got.Intent.Config(); err != nil || got.CompletionDigest == "" || input.User.Text() != "Question" || got.Intent.Matches(request) != nil {
		t.Fatalf("loaded turn = %+v, %v", got, err)
	}
}

func TestTurnAndContextRejectCanceledInvalidAndClosedWork(t *testing.T) {
	ctx := t.Context()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	store := new(inmemory.Store)
	key := session.TurnKey{Conversation: "c", ID: "one"}
	request := mustIntent(t, session.TurnConfig{RunRef: "run", Binding: "program", User: chat.NewUserMessage(chat.NewTextPart("Ask"))})
	completion := session.TurnCompletion{RunRef: "run"}
	if _, err := store.LoadTurn(ctx, session.TurnKey{Conversation: "c", ID: "bad\x00id"}); !errors.Is(err, session.ErrInvalidTurnID) {
		t.Fatalf("invalid turn lookup returned %v", err)
	}

	query := session.Range{Limit: 1}
	for _, f := range []func() error{
		func() error { _, err := store.BeginTurn(canceled, key, request); return err },
		func() error { _, err := store.LoadTurn(canceled, key); return err },
		func() error { return store.CompleteTurn(canceled, key, completion) },
		func() error { _, err := store.ReadRange(canceled, "c", query); return err },
		func() error { _, err := store.View(canceled, "c"); return err },
		func() error { return store.Compact(canceled, "c", session.ViewRevision{}, session.Summary{}) },
	} {
		if err := f(); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
	for _, f := range []func() error{
		func() error { _, err := store.BeginTurn(ctx, session.TurnKey{}, session.TurnIntent{}); return err },
		func() error { _, err := store.LoadTurn(ctx, session.TurnKey{ID: "one"}); return err },
		func() error { return store.CompleteTurn(ctx, session.TurnKey{}, session.TurnCompletion{}) },
		func() error { _, err := store.ReadRange(ctx, "", query); return err },
		func() error { _, err := store.View(ctx, " "); return err },
		func() error { return store.Compact(ctx, " ", session.ViewRevision{}, session.Summary{}) },
	} {
		if err := f(); !errors.Is(err, session.ErrInvalidConversationID) {
			t.Fatal(err)
		}
	}
	if _, err := store.ReadRange(ctx, "c", session.Range{}); !errors.Is(err, session.ErrInvalidRange) {
		t.Fatal(err)
	}
	if _, err := store.ReadRange(ctx, "c", session.Range{After: 1, Limit: 1}); !errors.Is(err, session.ErrInvalidRange) {
		t.Fatal(err)
	}
	if _, err := store.LoadTurn(ctx, key); !errors.Is(err, session.ErrTurnNotFound) {
		t.Fatal(err)
	}
	if err := store.Clear(ctx, "c"); err != nil {
		t.Fatal(err)
	}
	for _, f := range []func() error{
		func() error { _, err := store.BeginTurn(ctx, key, request); return err },
		func() error { _, err := store.LoadTurn(ctx, key); return err },
		func() error { return store.CompleteTurn(ctx, key, completion) },
		func() error { _, err := store.View(ctx, "c"); return err },
		func() error { return store.Compact(ctx, "c", session.ViewRevision{}, session.Summary{}) },
	} {
		if err := f(); !errors.Is(err, session.ErrConversationClosed) {
			t.Fatal(err)
		}
	}
}

func TestTurnAndDirectAppendHaveIndependentIdentities(t *testing.T) {
	ctx := t.Context()
	store := new(inmemory.Store)
	key := session.TurnKey{Conversation: "c", ID: "one"}
	direct := testBatch(t, "c", "one", chat.NewUserMessage(chat.NewTextPart("direct")))
	receipt, err := store.Append(ctx, direct)
	if err != nil {
		t.Fatal(err)
	}
	intent := mustIntent(t, session.TurnConfig{Binding: "model", RunRef: "run", User: chat.NewUserMessage(chat.NewTextPart("admitted"))})
	if _, err = store.BeginTurn(ctx, key, intent); err != nil {
		t.Fatal(err)
	}
	completion := session.TurnCompletion{RunRef: intent.RunRef(), Messages: []chat.Message{chat.NewSystemMessage("a new policy")}}
	if err = store.CompleteTurn(ctx, key, completion); !errors.Is(err, session.ErrSystemMessage) {
		t.Fatalf("a completed turn changed the system prompt: %v", err)
	}
	completion.Messages = nil
	if err = store.CompleteTurn(ctx, key, completion); err != nil {
		t.Fatal(err)
	}
	if retry, retryErr := store.Append(ctx, direct); retryErr != nil || retry != receipt {
		t.Fatalf("direct retry = %+v, %v", retry, retryErr)
	}
	history, err := store.Read(ctx, "c")
	if err != nil || len(history) != 2 || history[0].Text() != "direct" || history[1].Text() != "admitted" {
		t.Fatalf("stored history = %v, %v", history, err)
	}
}

func TestTurnKeepsItsRangeAndSummaryAcrossCompaction(t *testing.T) {
	ctx := t.Context()
	store := new(inmemory.Store)
	question := func(text string) chat.Message { return chat.NewUserMessage(chat.NewTextPart(text)) }
	batch, err := session.NewBatch("c", "seed", question("first"), question("second"), question("third"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Append(ctx, batch); err != nil {
		t.Fatal(err)
	}
	if err = store.Compact(ctx, "c", session.ViewRevision{Head: 3}, mustSummary(t, 1, "first summary")); err != nil {
		t.Fatal(err)
	}
	key := session.TurnKey{Conversation: "c", ID: "turn"}
	request := mustIntent(t, session.TurnConfig{RunRef: "run", Binding: "model", User: question("fourth")})
	original, err := store.BeginTurn(ctx, key, request)
	if err != nil {
		t.Fatal(err)
	}
	if len(original.History) != 3 {
		t.Fatalf("history = %v", original.History)
	}
	summary := original.History[0].Text()
	original.History[1].Parts[0].Text = "changed"
	original.Intent.Config().User.Parts[0].Text = "changed"
	if err = store.Compact(ctx, "c", session.ViewRevision{Head: 3, Covered: 1}, mustSummary(t, 2, "second summary")); err != nil {
		t.Fatal(err)
	}
	if err = store.CompleteTurn(ctx, key, session.TurnCompletion{RunRef: request.RunRef()}); err != nil {
		t.Fatal(err)
	}
	retry, err := store.BeginTurn(ctx, key, request)
	if err != nil {
		t.Fatal(err)
	}
	retry.History[2].Parts[0].Text = "changed"
	loaded, err := store.LoadTurn(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	for _, turn := range []session.Turn{retry, loaded} {
		if input := turn.Intent.Config(); turn.CompletionDigest == "" || input.User.Text() != "fourth" || len(turn.History) != 3 || turn.History[0].Text() != summary || turn.History[1].Text() != "second" {
			t.Fatalf("replayed turn = %+v", turn)
		}
	}
	if loaded.History[2].Text() != "third" {
		t.Fatalf("retry mutation leaked into history: %v", loaded.History)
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
