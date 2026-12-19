package inmemory_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/session"
	"github.com/Tangerg/scope/session/inmemory"
)

type pausedContext struct {
	context.Context
	once    sync.Once
	entered chan struct{}
	resume  chan struct{}
}

func (p *pausedContext) Err() error {
	p.once.Do(func() {
		close(p.entered)
		<-p.resume
	})
	return p.Context.Err()
}

func TestStalledTurnDoesNotSerializeOtherConversations(t *testing.T) {
	store := new(inmemory.Store)
	req := session.TurnRequest{Conversation: "slow", ID: "first", Binding: "chat", RunRef: "slow-run", User: chat.NewUserMessage(chat.NewTextPart("question"))}
	if _, err := store.BeginTurn(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	other := testBatch(t, "fast", "one", chat.NewUserMessage(chat.NewTextPart("ready")))
	paused := &pausedContext{Context: t.Context(), entered: make(chan struct{}), resume: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		done <- store.CompleteTurn(paused, session.TurnCompletion{Conversation: req.Conversation, ID: req.ID, RunRef: req.RunRef})
	}()
	select {
	case <-paused.entered:
	case err := <-done:
		t.Fatalf("completion skipped cancellation: %v", err)
	case <-time.After(3 * time.Second):
		close(paused.resume)
		t.Fatal("completion never reached the store")
	}
	written := make(chan error, 1)
	go func() {
		_, err := store.Append(t.Context(), other)
		written <- err
	}()
	select {
	case err := <-written:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(3 * time.Second):
		t.Error("another conversation could not append while a turn was stalled")
	}
	close(paused.resume)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestFailedAccessCannotPublishAnEmptyConversation(t *testing.T) {
	store := new(inmemory.Store)
	req := session.TurnRequest{Conversation: "missing", ID: "first", Binding: "chat", RunRef: "run", User: chat.NewUserMessage(chat.NewTextPart("question"))}
	if _, err := store.Read(t.Context(), req.Conversation); err != nil {
		t.Fatal(err)
	}
	if _, err := store.View(t.Context(), req.Conversation); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReadRange(t.Context(), req.Conversation, session.Range{Limit: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.LoadTurn(t.Context(), req.Conversation, req.ID); !errors.Is(err, session.ErrTurnNotFound) {
		t.Fatal(err)
	}
	if err := store.CompleteTurn(t.Context(), session.TurnCompletion{Conversation: req.Conversation, ID: req.ID, RunRef: req.RunRef}); !errors.Is(err, session.ErrTurnNotFound) {
		t.Fatal(err)
	}
	if err := store.Compact(t.Context(), req.Conversation, session.Compaction{}); !errors.Is(err, session.ErrUnsafeCompaction) {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	defer cancel()
	if _, err := store.BeginTurn(cancelAfterCheckContext{Context: canceled, cancel: cancel}, req); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if ids, err := store.Conversations(t.Context()); err != nil || len(ids) != 0 {
		t.Fatalf("empty conversations = %v, %v", ids, err)
	}
	if _, err := store.BeginTurn(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if ids, err := store.Conversations(t.Context()); err != nil || !slices.Equal(ids, []session.ConversationID{req.Conversation}) {
		t.Fatalf("active conversations = %v, %v", ids, err)
	}
}
