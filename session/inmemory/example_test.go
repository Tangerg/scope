package inmemory_test

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/session"
	"github.com/Tangerg/scope/session/inmemory"
)

func Example() {
	ctx := context.Background()
	store := new(inmemory.Store)
	message := chat.NewUserMessage(chat.NewTextPart("hello"))
	batch, err := session.NewBatch("demo", "first-turn", message)
	if err != nil {
		panic(err)
	}
	if _, err = store.Append(ctx, batch); err != nil {
		panic(err)
	}
	messages, err := store.Read(ctx, session.ConversationID("demo"))
	if err != nil {
		panic(err)
	}
	fmt.Println(len(messages), messages[0].Text())
	// Output: 1 hello
}

func Example_compactionAndRecall() {
	ctx := context.Background()
	store := new(inmemory.Store)
	for _, turn := range []struct {
		id   session.AppendID
		text string
	}{{"opening", "Door clearance is 2.4 meters."}, {"design", "Sketch the entrance."}} {
		batch, err := session.NewBatch("design", turn.id, chat.NewUserMessage(chat.NewTextPart(turn.text)),
			chat.NewAssistantMessage(chat.NewTextPart("Recorded.")))
		if err != nil {
			panic(err)
		}
		if _, err = store.Append(ctx, batch); err != nil {
			panic(err)
		}
	}
	compactor, err := session.NewCompactor(session.CompactorConfig{Store: store, KeepTurns: 1,
		Summarizer: session.SummarizerFunc(func(context.Context, []chat.Message) (string, error) {
			return "A door clearance was agreed.", nil
		})})
	if err != nil {
		panic(err)
	}
	if _, err = compactor.Compact(ctx, "design"); err != nil {
		panic(err)
	}
	view, err := store.View(ctx, "design")
	if err != nil {
		panic(err)
	}
	fmt.Println(view.Summary, len(view.Messages))
	recall, err := session.NewRecall(session.RecallConfig{
		Conversation: "design", Reader: store, MaxScanMessages: 4, MaxMatches: 1, MaxExcerptBytes: 64,
	})
	if err != nil {
		panic(err)
	}
	found, err := recall.Search(ctx, session.RecallQuery{Text: "clearance"})
	if err != nil {
		panic(err)
	}
	for _, match := range found.Matches {
		fmt.Println(match.Conversation, match.Position, match.Excerpt)
	}
	// Output:
	// A door clearance was agreed. 2
	// design 1 Door clearance is 2.4 meters.
}
