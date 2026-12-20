package inmemory_test

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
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

// This text-only example explicitly chooses a local estimate of one token per
// four serialized request bytes. A production host can bind its provider counter.
type requestSizeEstimate struct{}

func (requestSizeEstimate) CountInputTokens(_ context.Context, request *chat.Request) (int64, error) {
	wire, err := jsonv2.Marshal(request)
	return int64((len(wire) + 3) / 4), err
}

func Example_compactionAndRecall() {
	ctx := context.Background()
	store := new(inmemory.Store)
	for _, turn := range []struct {
		id   session.AppendID
		text string
	}{{"opening", "Door clearance is 2.4 meters. Keep it clear for maintenance crews and replacement equipment throughout the year."}, {"design", "Sketch the entrance."}} {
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
	reader, err := session.NewActiveReader(store)
	if err != nil {
		panic(err)
	}
	budget, err := chat.NewRequestBudget(chat.RequestBudgetConfig{Counter: requestSizeEstimate{}, ContextTokens: 116, OutputReserve: 8})
	if err != nil {
		panic(err)
	}
	middleware, err := session.NewMiddleware(session.MiddlewareConfig{Reader: reader, Writer: store, ConversationID: "design", Budget: budget})
	if err != nil {
		panic(err)
	}
	client := middleware.Call(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		answer := chat.NewAssistantMessage(chat.NewTextPart("Updated."))
		return chat.NewResponse(&chat.Output{Message: &answer, FinishReason: chat.FinishReasonStop}, nil)
	}))
	request, err := chat.NewRequest(chat.NewUserMessage(chat.NewTextPart("Please continue.")))
	if err != nil {
		panic(err)
	}
	answer, err := client.Call(ctx, request)
	if errors.Is(err, chat.ErrContextLimit) {
		if _, err = compactor.Compact(ctx, "design"); err != nil {
			panic(err)
		}
		answer, err = client.Call(ctx, request)
	}
	if err != nil {
		panic(err)
	}
	view, err := store.View(ctx, "design")
	if err != nil {
		panic(err)
	}
	fmt.Println(view.Summary.Text(), answer.Text())
	recall, err := session.NewRecall(session.RecallConfig{
		Conversation: "design", Reader: store, MaxScanMessages: 4, MaxMatches: 1, MaxExcerptBytes: len("Door clearance is 2.4 meters."),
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
	// A door clearance was agreed. Updated.
	// design 1 Door clearance is 2.4 meters.
}
