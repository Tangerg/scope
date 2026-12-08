// Command persistent_session continues a conversation in PostgreSQL. In the
// examples module, set SCOPE_EXAMPLE_POSTGRES_DSN to an example database and
// run go run ./agent/persistent_session desk "Use meters". Run it again with
// the same conversation ID and a new message. Each invocation reads the
// original first message from the database after committing the turn.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/session"
	"github.com/Tangerg/scope/sessionstores/postgres"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: persistent_session CONVERSATION MESSAGE")
		os.Exit(2)
	}
	if err := continueConversation(context.Background(), os.Getenv("SCOPE_EXAMPLE_POSTGRES_DSN"), os.Args[1], os.Args[2], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func continueConversation(ctx context.Context, dsn, conversation, text string, out io.Writer) error {
	if dsn == "" {
		return errors.New("set SCOPE_EXAMPLE_POSTGRES_DSN to an example database")
	}
	id, err := session.NewConversationID(conversation)
	if err != nil {
		return err
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return err
	}
	defer pool.Close()
	store, err := postgres.NewStore(ctx, postgres.StoreConfig{Pool: pool, TableName: "scope_example_messages", InitializeSchema: true})
	if err != nil {
		return err
	}
	middleware, err := session.NewMiddleware(session.MiddlewareConfig{ConversationID: id, Reader: store, Writer: store})
	if err != nil {
		return err
	}
	model := middleware.Call(chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
		reply := chat.NewAssistantMessage(chat.NewTextPart(fmt.Sprintf("Read %d messages.", len(request.Messages))))
		return chat.NewResponse(&chat.Output{Message: &reply, FinishReason: chat.FinishReasonStop}, nil)
	}))
	request, err := chat.NewRequest(chat.NewUserMessage(chat.NewTextPart(text)))
	if err != nil {
		return err
	}
	response, err := model.Call(ctx, request)
	if err != nil {
		return err
	}
	page, err := store.ReadRange(ctx, id, session.Range{Limit: 1})
	if err != nil {
		return err
	}
	if len(page.Messages) != 1 {
		return errors.New("expected the committed conversation's first message")
	}
	_, err = fmt.Fprintf(out, "%s Original first message: %s\n", response.Text(), page.Messages[0].Text())
	return err
}
