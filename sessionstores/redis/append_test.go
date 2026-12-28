package redis

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	sdkredis "github.com/redis/go-redis/v9"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/session"
)

type appendReplyClient struct {
	status    int64
	failure   error
	calls     int
	keys      []string
	arguments []any
}

func (a *appendReplyClient) Eval(ctx context.Context, _ string, keys []string, arguments ...any) *sdkredis.Cmd {
	a.calls++
	a.keys, a.arguments = keys, arguments
	result := sdkredis.NewCmd(ctx)
	result.SetVal(a.status)
	result.SetErr(a.failure)
	return result
}

func TestAppendProjectsOnlyAcknowledgedReceipts(t *testing.T) {
	batch, err := session.NewBatch("conversation", "append", chat.NewUserMessage(chat.NewTextPart("message")))
	if err != nil {
		t.Fatal(err)
	}
	transportFailure := errors.New("reply unavailable")
	for _, test := range []struct {
		name             string
		status           int64
		failure, wantErr error
	}{
		{name: "accepted", status: scriptAccepted},
		{name: "conflict", status: scriptConflict, wantErr: session.ErrAppendConflict},
		{name: "closed", status: scriptClosed, wantErr: session.ErrConversationClosed},
		{name: "unresolved", failure: transportFailure, wantErr: transportFailure},
		{name: "invalid acknowledgment", status: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := &appendReplyClient{status: test.status, failure: test.failure}
			store, err := NewStore(t.Context(), StoreConfig{Client: client, ScanNodes: func(context.Context, func(context.Context, *sdkredis.Client) error) error {
				return errors.New("unexpected enumeration")
			}})
			if err != nil {
				t.Fatal(err)
			}
			receipt, err := store.Append(t.Context(), batch)
			if test.status == scriptAccepted {
				if err != nil || receipt.ValidateFor(batch) != nil {
					t.Fatalf("receipt=%+v error=%v", receipt, err)
				}
			} else if receipt != (session.Receipt{}) || err == nil || test.wantErr != nil && !errors.Is(err, test.wantErr) {
				t.Fatalf("receipt=%+v error=%v", receipt, err)
			}
			want := []any{operationAppend, batch.Receipt().ID.String(), batch.Receipt().Digest, batch.Transcript().JSON(), int64(0)}
			if client.calls != 1 || !slices.Equal(client.keys, store.scriptKeys(batch.Receipt().ConversationID)) || !reflect.DeepEqual(client.arguments, want) {
				t.Fatalf("calls=%d keys=%v arguments=%v", client.calls, client.keys, client.arguments)
			}
		})
	}
}
