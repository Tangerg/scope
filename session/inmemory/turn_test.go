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
	request := session.TurnRequest{Conversation: "c", ID: "turn", RunRef: "run", Binding: "model", User: chat.NewUserMessage(chat.NewTextPart("Question"))}
	for _, trial := range []struct {
		state string
		want  error
	}{
		{`{"z":9007199254740993,"a":1}`, nil},
		{`{ "a": 1, "z": 9007199254740993 }`, nil},
		{`{"a":1,"z":9007199254740992}`, session.ErrTurnConflict},
	} {
		if err := request.Options.Extensions.Set("model/state", json.RawMessage(trial.state)); err != nil {
			t.Fatal(err)
		}
		if _, err := store.BeginTurn(t.Context(), request); !errors.Is(err, trial.want) {
			t.Errorf("retry with %s returned %v", trial.state, err)
		}
	}
}

func TestOneManagedTurnOwnsTheSlotAndFrozenInput(t *testing.T) {
	store := new(inmemory.Store)
	ctx := t.Context()
	request := session.TurnRequest{Conversation: "c", ID: "stable", RunRef: "run", Binding: "program",
		System: []chat.Message{chat.NewSystemMessage("Use the approved policy.")}, User: chat.NewUserMessage(chat.NewTextPart("Question"))}
	completion := session.TurnCompletion{Conversation: "c", ID: "stable", RunRef: "run", Messages: []chat.Message{chat.NewAssistantMessage(chat.NewTextPart("Answer"))}}
	if completionErr := store.CompleteTurn(ctx, completion); !errors.Is(completionErr, session.ErrTurnNotFound) {
		t.Fatalf("unadmitted completion = %v", completionErr)
	}
	first, err := store.BeginTurn(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	first.Input().Messages[0] = chat.NewSystemMessage("Changed")
	var readers sync.WaitGroup
	for range 8 {
		readers.Go(func() {
			repeated, repeatErr := store.BeginTurn(ctx, request)
			if repeatErr != nil || repeated.RunRef != "run" || repeated.Input().Messages[0].Text() != "Use the approved policy." {
				t.Errorf("repeated acceptance = %+v, %v", repeated, repeatErr)
			}
		})
	}
	readers.Wait()
	changed := request
	changed.User = chat.NewUserMessage(chat.NewTextPart("Different"))
	if _, conflict := store.BeginTurn(ctx, changed); !errors.Is(conflict, session.ErrTurnConflict) {
		t.Fatalf("changed intent = %v", conflict)
	}
	changed.ID = "new"
	if _, busy := store.BeginTurn(ctx, changed); !errors.Is(busy, session.ErrTurnInProgress) {
		t.Fatalf("parallel admission = %v", busy)
	}
	batch, err := session.NewBatch("c", "direct", changed.User)
	if err != nil {
		t.Fatal(err)
	}
	if _, busy := store.Append(ctx, batch); !errors.Is(busy, session.ErrTurnInProgress) {
		t.Fatalf("concurrent append = %v", busy)
	}
	wrong := completion
	wrong.RunRef = "another-run"
	if conflict := store.CompleteTurn(ctx, wrong); !errors.Is(conflict, session.ErrTurnConflict) {
		t.Fatalf("foreign completion = %v", conflict)
	}
	for range 2 {
		if completeErr := store.CompleteTurn(ctx, completion); completeErr != nil {
			t.Fatal(completeErr)
		}
	}
	wrong = completion
	wrong.Messages = nil
	if conflict := store.CompleteTurn(ctx, wrong); !errors.Is(conflict, session.ErrTurnConflict) {
		t.Fatalf("changed completion = %v", conflict)
	}
	got, err := store.LoadTurn(ctx, "c", "stable")
	if err != nil || got.CompletionDigest == "" || got.User.Text() != "Question" || got.Matches(request) != nil {
		t.Fatalf("loaded turn = %+v, %v", got, err)
	}
}

func TestTurnAndContextRejectCanceledInvalidAndClosedWork(t *testing.T) {
	ctx := t.Context()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	store := new(inmemory.Store)
	request := session.TurnRequest{Conversation: "c", ID: "one", RunRef: "run", Binding: "program", User: chat.NewUserMessage(chat.NewTextPart("Ask"))}
	completion := session.TurnCompletion{Conversation: "c", ID: "one", RunRef: "run"}
	if _, err := store.LoadTurn(ctx, "c", "bad\x00id"); !errors.Is(err, session.ErrInvalidTurnID) {
		t.Fatalf("invalid turn lookup returned %v", err)
	}
	compaction := session.Compaction{}
	query := session.Range{Limit: 1}
	for _, f := range []func() error{
		func() error { _, err := store.BeginTurn(canceled, request); return err },
		func() error { _, err := store.LoadTurn(canceled, "c", "one"); return err },
		func() error { return store.CompleteTurn(canceled, completion) },
		func() error { _, err := store.ReadRange(canceled, "c", query); return err },
		func() error { _, err := store.View(canceled, "c"); return err },
		func() error { return store.Compact(canceled, "c", compaction) },
	} {
		if err := f(); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
	for _, f := range []func() error{
		func() error { _, err := store.BeginTurn(ctx, session.TurnRequest{}); return err },
		func() error { _, err := store.LoadTurn(ctx, "", "one"); return err },
		func() error { return store.CompleteTurn(ctx, session.TurnCompletion{}) },
		func() error { _, err := store.ReadRange(ctx, "", query); return err },
		func() error { _, err := store.View(ctx, " "); return err },
		func() error { return store.Compact(ctx, " ", compaction) },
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
	if _, err := store.LoadTurn(ctx, "c", "one"); !errors.Is(err, session.ErrTurnNotFound) {
		t.Fatal(err)
	}
	if err := store.Clear(ctx, "c"); err != nil {
		t.Fatal(err)
	}
	for _, f := range []func() error{
		func() error { _, err := store.BeginTurn(ctx, request); return err },
		func() error { _, err := store.LoadTurn(ctx, "c", "one"); return err },
		func() error { return store.CompleteTurn(ctx, completion) },
		func() error { _, err := store.View(ctx, "c"); return err },
		func() error { return store.Compact(ctx, "c", compaction) },
	} {
		if err := f(); !errors.Is(err, session.ErrConversationClosed) {
			t.Fatal(err)
		}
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
	if err = store.Compact(ctx, "c", session.Compaction{Expected: session.ViewRevision{Head: 3}, Covered: 1, Summary: "first summary"}); err != nil {
		t.Fatal(err)
	}
	request := session.TurnRequest{Conversation: "c", ID: "turn", RunRef: "run", Binding: "model", User: question("fourth")}
	original, err := store.BeginTurn(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if len(original.History) != 3 {
		t.Fatalf("history = %v", original.History)
	}
	summary := original.History[0].Text()
	original.History[1].Parts[0].Text = "changed"
	original.User.Parts[0].Text = "changed"
	if err = store.Compact(ctx, "c", session.Compaction{Expected: session.ViewRevision{Head: 3, Covered: 1}, Covered: 2, Summary: "second summary"}); err != nil {
		t.Fatal(err)
	}
	if err = store.CompleteTurn(ctx, session.TurnCompletion{Conversation: "c", ID: request.ID, RunRef: request.RunRef}); err != nil {
		t.Fatal(err)
	}
	retry, err := store.BeginTurn(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	retry.History[2].Parts[0].Text = "changed"
	loaded, err := store.LoadTurn(ctx, "c", request.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, turn := range []session.Turn{retry, loaded} {
		if turn.CompletionDigest == "" || turn.User.Text() != "fourth" || len(turn.History) != 3 || turn.History[0].Text() != summary || turn.History[1].Text() != "second" {
			t.Fatalf("replayed turn = %+v", turn)
		}
	}
	if loaded.History[2].Text() != "third" {
		t.Fatalf("retry mutation leaked into history: %v", loaded.History)
	}
}
