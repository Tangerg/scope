package session_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	otelsession "github.com/Tangerg/scope/otel/session"
	"github.com/Tangerg/scope/session"
	"github.com/Tangerg/scope/session/inmemory"
)

func TestSessionObservesManagedTurnAndActiveContext(t *testing.T) {
	middleware, rig := newHistoryMiddleware(t)
	store := new(inmemory.Store)
	const id session.ConversationID = "private-session"
	turns := middleware.Turns(store)
	user := chat.NewUserMessage(chat.NewTextPart("Private text"))
	key := session.TurnKey{Conversation: id, ID: "private-turn"}
	intent, err := session.NewTurnIntent(session.TurnConfig{RunRef: "private-run", Binding: "fixture", User: user})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := turns.BeginTurn(t.Context(), key, intent)
	if err != nil {
		t.Fatal(err)
	}
	if _, loadErr := turns.LoadTurn(t.Context(), key); loadErr != nil {
		t.Fatal(loadErr)
	}
	if completeErr := turns.CompleteTurn(t.Context(), key, session.TurnCompletion{RunRef: turn.Intent.RunRef()}); completeErr != nil {
		t.Fatal(completeErr)
	}
	view, err := middleware.Context(store).View(t.Context(), id)
	if err != nil || len(view.Messages) != 1 {
		t.Fatalf("view = %+v, %v", view, err)
	}
	if stale := middleware.Context(store).Compact(t.Context(), id, session.ViewRevision{}, session.Summary{}); !errors.Is(stale, session.ErrContextConflict) {
		t.Fatalf("compaction = %v", stale)
	}
	if _, rangeErr := middleware.Range(store).ReadRange(t.Context(), id, session.Range{Limit: 1}); rangeErr != nil {
		t.Fatal(rangeErr)
	}
	recall, err := session.NewRecall(session.RecallConfig{Reader: store, Conversation: id, MaxScanMessages: 2, MaxMatches: 1, MaxExcerptBytes: 32})
	if err != nil {
		t.Fatal(err)
	}
	if _, recallErr := middleware.Recall(recall).Search(t.Context(), session.RecallQuery{Text: "Private"}); recallErr != nil {
		t.Fatal(recallErr)
	}
	if spans := rig.spans.Ended(); len(spans) != 7 {
		t.Fatalf("spans = %d", len(spans))
	} else {
		for _, span := range spans {
			for _, attr := range span.Attributes() {
				if strings.Contains(strings.ToLower(attr.Value.String()), "private") && string(attr.Key) != "gen_ai.conversation.id" {
					t.Fatalf("content exposed by %q", attr.Key)
				}
			}
		}
	}
	if middleware.Context(nil) != nil || middleware.Range(nil) != nil || middleware.Recall(nil) != nil || middleware.Turns(nil) != nil {
		t.Fatal("nil capability was wrapped")
	}
	invalid := otelsession.Middleware{}
	for _, invalidCall := range []func() error{
		func() error { _, err := invalid.Context(store).View(t.Context(), id); return err },
		func() error {
			return invalid.Context(store).Compact(t.Context(), id, session.ViewRevision{}, session.Summary{})
		},
		func() error { _, err := invalid.Range(store).ReadRange(t.Context(), id, session.Range{}); return err },
		func() error { _, err := invalid.Recall(recall).Search(t.Context(), session.RecallQuery{}); return err },
		func() error { _, err := invalid.Turns(store).LoadTurn(t.Context(), key); return err },
		func() error { _, err := invalid.Turns(store).BeginTurn(t.Context(), key, intent); return err },
		func() error { return invalid.Turns(store).CompleteTurn(t.Context(), key, session.TurnCompletion{}) },
	} {
		if err := invalidCall(); !errors.Is(err, otelsession.ErrInvalidConfig) {
			t.Fatal(err)
		}
	}
}
