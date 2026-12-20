package inmemory_test

import (
	"context"
	"errors"
	"testing"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/session"
	"github.com/Tangerg/scope/session/inmemory"
)

func TestCompactionPreservesSignedAssistantText(t *testing.T) {
	store := new(inmemory.Store)
	signed := chat.NewTextPart("answer")
	if err := signed.Metadata.Set("provider/part_state", map[string]string{"signature": "issued"}); err != nil {
		t.Fatal(err)
	}
	user := chat.NewUserMessage(chat.NewTextPart("question"))
	batch, err := session.NewBatch("c", "append", user, chat.NewAssistantMessage(signed), user)
	if err != nil {
		t.Fatal(err)
	}
	if _, appendErr := store.Append(t.Context(), batch); appendErr != nil {
		t.Fatal(appendErr)
	}
	err = store.Compact(t.Context(), "c", session.ViewRevision{Head: 3}, mustSummary(t, 2, "previous exchange"))
	if !errors.Is(err, session.ErrUnsafeCompaction) || !errors.Is(err, chat.ErrContextReplay) {
		t.Fatalf("compaction discarded signed text: %v", err)
	}
	view, err := store.View(t.Context(), "c")
	if err != nil || view.Revision().Covered != 0 || len(view.Messages) != 3 {
		t.Fatalf("failed compaction changed the view: %+v, %v", view, err)
	}
}

func TestCompactionConflictsWithNewHeadAndRecallKeepsOriginal(t *testing.T) {
	store := new(inmemory.Store)
	appendPair := func(id session.AppendID, text string) {
		t.Helper()
		batch, err := session.NewBatch("c", id, chat.NewUserMessage(chat.NewTextPart(text)), chat.NewAssistantMessage(chat.NewTextPart("received")))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.Append(t.Context(), batch); err != nil {
			t.Fatal(err)
		}
	}
	appendPair("first", "早期重要约束：只用公制单位")
	appendPair("second", "What is the summary?")
	conflict, err := session.NewCompactor(session.CompactorConfig{Store: store, KeepTurns: 1, Summarizer: session.SummarizerFunc(func(_ context.Context, messages []chat.Message) (string, error) {
		if len(messages) != 2 {
			t.Fatalf("summary input = %v", messages)
		}
		appendPair("concurrent", "Newest user message")
		return "stale", nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	if changed, compactErr := conflict.Compact(t.Context(), "c"); changed || !errors.Is(compactErr, session.ErrContextConflict) {
		t.Fatalf("stale compaction = %t, %v", changed, compactErr)
	}
	view, err := store.View(t.Context(), "c")
	if err != nil || view.Revision().Head != 6 || view.Revision().Covered != 0 || view.Summary.Text() != "" {
		t.Fatalf("view after conflict = %+v, %v", view, err)
	}
	compactor, err := session.NewCompactor(session.CompactorConfig{Store: store, KeepTurns: 1, Summarizer: session.SummarizerFunc(func(context.Context, []chat.Message) (string, error) { return "Earlier messages summarized", nil })})
	if err != nil {
		t.Fatal(err)
	}
	if changed, compactErr := compactor.Compact(t.Context(), "c"); !changed || compactErr != nil {
		t.Fatalf("current compaction = %t, %v", changed, compactErr)
	}
	reader, err := session.NewActiveReader(store)
	if err != nil {
		t.Fatal(err)
	}
	active, err := reader.Read(t.Context(), "c")
	if err != nil || len(active) != 3 || active[1].Text() != "Newest user message" {
		t.Fatalf("active context = %v, %v", active, err)
	}
	recall, err := session.NewRecall(session.RecallConfig{Reader: store, Conversation: "c", MaxScanMessages: 2, MaxMatches: 1, MaxExcerptBytes: 16})
	if err != nil {
		t.Fatal(err)
	}
	result, err := recall.Search(t.Context(), session.RecallQuery{Text: "公制"})
	if err != nil || len(result.Matches) != 1 || result.Matches[0].Position != 1 || result.Head != 6 || len(result.Matches[0].Excerpt) > 16 || !utf8.ValidString(result.Matches[0].Excerpt) {
		t.Fatalf("recall = %+v, %v", result, err)
	}
	if err := store.Clear(t.Context(), "c"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReadRange(t.Context(), "c", session.Range{Limit: 1}); !errors.Is(err, session.ErrConversationClosed) {
		t.Fatalf("range after closure = %v", err)
	}
}

func mustSummary(t *testing.T, covered session.Cursor, text string) session.Summary {
	t.Helper()
	summary, err := session.NewSummary(covered, text)
	if err != nil {
		t.Fatal(err)
	}
	return summary
}

func TestActiveReaderTransfersOnlyDetachedHistory(t *testing.T) {
	store := new(inmemory.Store)
	reader, err := session.NewActiveReader(store)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if empty, readErr := reader.Read(ctx, "c"); readErr != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("unknown conversation returned %#v, %v", empty, readErr)
	}
	user := chat.NewUserMessage(chat.NewTextPart("latest"))
	batch, err := session.NewBatch("c", "first", chat.NewUserMessage(chat.NewTextPart("earlier")), user)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Append(ctx, batch); err != nil {
		t.Fatal(err)
	}
	for _, covered := range []session.Cursor{0, 1} {
		if covered != 0 {
			if err = store.Compact(ctx, "c", session.ViewRevision{Head: 2}, mustSummary(t, covered, "summary")); err != nil {
				t.Fatal(err)
			}
		}
		messages, readErr := reader.Read(ctx, "c")
		if readErr != nil || len(messages) != 2 {
			t.Fatal(messages, readErr)
		}
		messages[1].Parts[0].Text = "changed by caller"
		view, viewErr := store.View(ctx, "c")
		if viewErr != nil || view.Revision() != (session.ViewRevision{Head: 2, Covered: covered}) || view.Messages[len(view.Messages)-1].Text() != "latest" {
			t.Fatalf("reader modified stored history: %+v, %v", view, viewErr)
		}
	}
}
