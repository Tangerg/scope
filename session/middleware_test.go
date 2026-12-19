package session_test

import (
	"context"
	"errors"
	"iter"
	"slices"
	"sync"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/media"
	toolcontract "github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/session"
	"github.com/Tangerg/scope/session/inmemory"
)

func TestNewRejectsNilHistoryCapabilities(t *testing.T) {
	if _, err := session.NewMiddleware(session.MiddlewareConfig{}); !errors.Is(err, session.ErrNilReader) {
		t.Fatalf("New(nil) error = %v", err)
	}
	var typedNil *recordingStore
	for _, writer := range []session.Writer{nil, typedNil} {
		if _, err := session.NewMiddleware(session.MiddlewareConfig{Reader: new(inmemory.Store), Writer: writer, ConversationID: "conversation-1"}); !errors.Is(err, session.ErrNilWriter) {
			t.Fatalf("nil writer error = %v", err)
		}
	}
	if _, err := session.NewMiddleware(session.MiddlewareConfig{Reader: typedNil, Writer: typedNil, ConversationID: "conversation-1"}); !errors.Is(err, session.ErrNilReader) {
		t.Fatalf("New(typed nil) error = %v", err)
	}
}

func TestCallReplaysInStableOrderAndPersistsOnlyFreshExchange(t *testing.T) {
	store := &recordingStore{read: []chat.Message{
		chat.NewUserMessage(chat.NewTextPart("stored user")),
	}}
	middleware := mustMiddleware(t, store)

	var received *chat.Request
	model := chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
		received = request
		return response(chat.NewAssistantMessage(chat.NewTextPart("answer"))), nil
	})
	request := mustRequest(t,
		chat.NewSystemMessage("live system"),
		chat.NewUserMessage(chat.NewTextPart("fresh user")),
	)
	got, err := middleware.Call(model).Call(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if got.Text() != "answer" {
		t.Fatalf("response text = %q", got.Text())
	}
	assertMessages(t, received.Messages,
		messageKey{chat.RoleSystem, "live system"},
		messageKey{chat.RoleUser, "stored user"},
		messageKey{chat.RoleUser, "fresh user"},
	)
	writes := store.writesSnapshot()
	if len(writes) != 1 {
		t.Fatalf("write batches = %d", len(writes))
	}
	assertMessages(t, writes[0],
		messageKey{chat.RoleUser, "fresh user"},
		messageKey{chat.RoleAssistant, "answer"},
	)
}

// The request owns its system prefix; a stored system message would compete
// with it, so a Reader that returns one fails before the model runs.
func TestCallRejectsStoredSystemMessagesBeforeModel(t *testing.T) {
	store := &recordingStore{read: []chat.Message{chat.NewSystemMessage("stale stored system")}}
	middleware := mustMiddleware(t, store)
	model := chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		t.Fatal("model received a stored system message")
		return nil, nil
	})
	request := mustRequest(t, chat.NewUserMessage(chat.NewTextPart("question")))
	if _, err := middleware.Call(model).Call(t.Context(), request); !errors.Is(err, session.ErrSystemMessage) {
		t.Fatalf("stored system message error = %v, want ErrSystemMessage", err)
	}
}

func TestCallValidatesCompleteResponseBeforePersisting(t *testing.T) {
	assistant := chat.NewAssistantMessage(chat.NewTextPart("answer"))
	for _, test := range []struct {
		name     string
		response *chat.Response
		valid    bool
	}{
		{name: "nil response"},
		{name: "nil output", response: &chat.Response{}},
		{name: "missing finish reason", response: &chat.Response{Output: &chat.Output{Message: &assistant}}},
		{name: "invalid role", response: response(chat.NewUserMessage(chat.NewTextPart("answer")))},
		{name: "invalid message", response: response(chat.NewAssistantMessage(chat.NewTextPart("\xff")))},
		{name: "invalid metadata", response: &chat.Response{Output: &chat.Output{Message: &assistant, FinishReason: chat.FinishReasonStop}, Metadata: &chat.ResponseMetadata{Model: " padded "}}},
		{name: "valid empty response", response: &chat.Response{Output: &chat.Output{FinishReason: chat.FinishReasonStop}}, valid: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := &recordingStore{}
			model := chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
				return test.response, nil
			})
			got, err := mustMiddleware(t, store).Call(model).Call(t.Context(), mustRequest(t, chat.NewUserMessage(chat.NewTextPart("hello"))))
			if got != test.response || test.valid && err != nil || !test.valid && !errors.Is(err, chat.ErrInvalidResponse) {
				t.Fatalf("response=%p error=%v, want response=%p valid=%t", got, err, test.response, test.valid)
			}
			if _, writes := store.counts(); writes != 0 {
				t.Fatalf("response without a persistable valid assistant wrote %d batches", writes)
			}
		})
	}
}

func TestCallPreservesReadModelAndWriteErrors(t *testing.T) {
	readErr := errors.New("read failed")
	store := &recordingStore{readErr: readErr}
	middleware := mustMiddleware(t, store)
	modelCalled := false
	model := chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		modelCalled = true
		return nil, nil
	})
	request := mustRequest(t, chat.NewUserMessage(chat.NewTextPart("hello")))
	if _, err := middleware.Call(model).Call(t.Context(), request); !errors.Is(err, readErr) {
		t.Fatalf("read error = %v", err)
	}
	if modelCalled {
		t.Fatal("model called after read failure")
	}

	modelErr := errors.New("model failed")
	modelResponse := response(chat.NewAssistantMessage(chat.NewTextPart("partial")))
	store = &recordingStore{}
	middleware = mustMiddleware(t, store)
	got, err := middleware.Call(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		return modelResponse, modelErr
	})).Call(t.Context(), request)
	if got != modelResponse || !errors.Is(err, modelErr) {
		t.Fatalf("model result = %p, %v", got, err)
	}
	if _, writes := store.counts(); writes != 0 {
		t.Fatalf("writes after model error = %d", writes)
	}

	writeErr := errors.New("write failed")
	store = &recordingStore{writeErr: writeErr}
	middleware = mustMiddleware(t, store)
	modelResponse = response(chat.NewAssistantMessage(chat.NewTextPart("answer")))
	got, err = middleware.Call(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		return modelResponse, nil
	})).Call(t.Context(), request)
	if got != modelResponse || !errors.Is(err, writeErr) {
		t.Fatalf("write result = %p, %v", got, err)
	}
}

func TestCallDefersToolCallUntilCompleteToolExchange(t *testing.T) {
	store := &recordingStore{}
	middleware := mustMiddleware(t, store)
	user := chat.NewUserMessage(chat.NewTextPart("weather?"))
	call := chat.NewAssistantMessage(chat.NewToolCallPart(chat.ToolCall{
		ID: "call-1", Name: "weather", Arguments: `{}`,
	}))
	tool := chat.NewToolMessage(chat.ToolResult{ID: "call-1", Name: "weather", Output: toolcontract.NewTextOutput("sunny")})

	if _, err := middleware.Call(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		return response(call), nil
	})).Call(t.Context(), mustRequest(t, user)); err != nil {
		t.Fatal(err)
	}
	if _, writes := store.counts(); writes != 0 {
		t.Fatalf("tool-call turn writes = %d", writes)
	}

	if _, err := middleware.Call(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		return response(chat.NewAssistantMessage(chat.NewTextPart("sunny"))), nil
	})).Call(t.Context(), mustRequest(t, user, call, tool)); err != nil {
		t.Fatal(err)
	}
	writes := store.writesSnapshot()
	if len(writes) != 1 {
		t.Fatalf("write batches = %d", len(writes))
	}
	if len(writes[0]) != 4 || writes[0][0].Role != chat.RoleUser || writes[0][1].Role != chat.RoleAssistant || writes[0][2].Role != chat.RoleTool || writes[0][3].Text() != "sunny" {
		t.Fatalf("complete exchange = %#v", writes[0])
	}
}

func TestCallPersistsExchangeBeforeCallerReusesValues(t *testing.T) {
	image, err := media.NewBytes("image/png", []byte{1, 2, 3})
	if err != nil {
		t.Fatal(err)
	}
	user := chat.NewUserMessage(chat.NewMediaPart(image))
	if setErr := user.Metadata.Set("turn", 1); setErr != nil {
		t.Fatal(setErr)
	}
	request := mustRequest(t, user)
	store := new(inmemory.Store)
	middleware := mustMiddleware(t, store)
	got, err := middleware.Call(chat.ModelFunc(func(_ context.Context, prepared *chat.Request) (*chat.Response, error) {
		if string(prepared.Messages[0].Metadata.Raw("turn")) != "1" || prepared.Messages[0].Parts[0].Media.Source.Bytes[0] != 1 {
			t.Fatalf("prepared input = %#v", prepared.Messages)
		}
		return response(chat.NewAssistantMessage(chat.NewTextPart("answer"))), nil
	})).Call(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	request.Messages[0].Metadata.Delete("turn")
	request.Messages[0].Parts[0].Media.Source.Bytes[0] = 9
	got.Output.Message.Parts[0].Text = "edited"
	stored, err := store.Read(t.Context(), "conversation-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 2 || string(stored[0].Metadata.Raw("turn")) != "1" || stored[0].Parts[0].Media.Source.Bytes[0] != 1 || stored[1].Text() != "answer" {
		t.Fatalf("persisted exchange was aliased: %#v", stored)
	}
}

func TestCallRejectsInvalidStoredMessagesBeforeModel(t *testing.T) {
	for _, role := range []chat.Role{chat.RoleSystem, chat.RoleUser} {
		t.Run(string(role), func(t *testing.T) {
			store := &recordingStore{read: []chat.Message{{Role: role}}}
			middleware := mustMiddleware(t, store)
			called := false
			model := chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
				called = true
				return response(chat.NewAssistantMessage(chat.NewTextPart("answer"))), nil
			})
			request := mustRequest(t, chat.NewUserMessage(chat.NewTextPart("question")))
			if _, err := middleware.Call(model).Call(t.Context(), request); !errors.Is(err, chat.ErrInvalidMessage) {
				t.Fatalf("stored message error = %v, want ErrInvalidMessage", err)
			}
			if called {
				t.Fatal("model received invalid stored history")
			}
			if _, writes := store.counts(); writes != 0 {
				t.Fatalf("writes after invalid stored history = %d, want 0", writes)
			}
		})
	}
}

func TestStreamIsLazyAndPersistsOnlyNaturalCompletion(t *testing.T) {
	store := &recordingStore{}
	middleware := mustMiddleware(t, store)
	started := false
	closed := false
	streamer := chat.StreamerFunc(func(context.Context, *chat.Request) iter.Seq2[*chat.ResponseDelta, error] {
		started = true
		return func(yield func(*chat.ResponseDelta, error) bool) {
			defer func() { closed = true }()
			if !yield(chunk("hel", ""), nil) {
				return
			}
			yield(chunk("lo", chat.FinishReasonStop), nil)
		}
	})
	sequence := middleware.Stream(streamer).Stream(t.Context(), mustRequest(t, chat.NewUserMessage(chat.NewTextPart("hello"))))
	if started {
		t.Fatal("streamer started before iteration")
	}
	if reads, _ := store.counts(); reads != 0 {
		t.Fatalf("reads before iteration = %d", reads)
	}
	var texts []string
	for response, err := range sequence {
		if err != nil {
			t.Fatal(err)
		}
		texts = append(texts, response.Text())
	}
	if !started || !closed || !slices.Equal(texts, []string{"hel", "lo"}) {
		t.Fatalf("stream state started=%v closed=%v texts=%v", started, closed, texts)
	}
	writes := store.writesSnapshot()
	if len(writes) != 1 {
		t.Fatalf("write batches = %d", len(writes))
	}
	assertMessages(t, writes[0],
		messageKey{chat.RoleUser, "hello"},
		messageKey{chat.RoleAssistant, "hello"},
	)
}

func TestStreamDoesNotPersistOnEarlyStopProviderErrorOrMalformedChunk(t *testing.T) {
	t.Run("early stop", func(t *testing.T) {
		store := &recordingStore{}
		middleware := mustMiddleware(t, store)
		closed := false
		streamer := chat.StreamerFunc(func(context.Context, *chat.Request) iter.Seq2[*chat.ResponseDelta, error] {
			return func(yield func(*chat.ResponseDelta, error) bool) {
				defer func() { closed = true }()
				if !yield(chunk("first", ""), nil) {
					return
				}
				yield(chunk("second", chat.FinishReasonStop), nil)
			}
		})
		sequence := middleware.Stream(streamer).Stream(t.Context(), mustRequest(t, chat.NewUserMessage(chat.NewTextPart("hello"))))
		sequence(func(*chat.ResponseDelta, error) bool { return false })
		if !closed {
			t.Fatal("provider resources were not released")
		}
		if _, writes := store.counts(); writes != 0 {
			t.Fatalf("writes = %d", writes)
		}
	})

	t.Run("provider error", func(t *testing.T) {
		providerErr := errors.New("provider failed")
		store := &recordingStore{}
		middleware := mustMiddleware(t, store)
		streamer := chat.StreamerFunc(func(context.Context, *chat.Request) iter.Seq2[*chat.ResponseDelta, error] {
			return func(yield func(*chat.ResponseDelta, error) bool) {
				if !yield(chunk("partial", ""), nil) {
					return
				}
				yield(nil, providerErr)
			}
		})
		var gotErr error
		for _, err := range middleware.Stream(streamer).Stream(t.Context(), mustRequest(t, chat.NewUserMessage(chat.NewTextPart("hello")))) {
			if err != nil {
				gotErr = err
			}
		}
		if !errors.Is(gotErr, providerErr) {
			t.Fatalf("stream error = %v", gotErr)
		}
		if _, writes := store.counts(); writes != 0 {
			t.Fatalf("writes = %d", writes)
		}
	})

	t.Run("malformed chunk", func(t *testing.T) {
		store := &recordingStore{}
		middleware := mustMiddleware(t, store)
		streamer := chat.StreamerFunc(func(context.Context, *chat.Request) iter.Seq2[*chat.ResponseDelta, error] {
			return func(yield func(*chat.ResponseDelta, error) bool) {
				yield(&chat.ResponseDelta{}, nil)
			}
		})
		var errorsSeen int
		for _, err := range middleware.Stream(streamer).Stream(t.Context(), mustRequest(t, chat.NewUserMessage(chat.NewTextPart("hello")))) {
			if err != nil {
				errorsSeen++
			}
		}
		if errorsSeen != 1 {
			t.Fatalf("errors seen = %d", errorsSeen)
		}
		if _, writes := store.counts(); writes != 0 {
			t.Fatalf("writes = %d", writes)
		}
	})
}

func TestStreamReportsWriteFailureAndNilSequence(t *testing.T) {
	writeErr := errors.New("write failed")
	store := &recordingStore{writeErr: writeErr}
	middleware := mustMiddleware(t, store)
	streamer := chat.StreamerFunc(func(context.Context, *chat.Request) iter.Seq2[*chat.ResponseDelta, error] {
		return func(yield func(*chat.ResponseDelta, error) bool) {
			yield(chunk("answer", chat.FinishReasonStop), nil)
		}
	})
	var gotErr error
	var chunks int
	for response, err := range middleware.Stream(streamer).Stream(t.Context(), mustRequest(t, chat.NewUserMessage(chat.NewTextPart("hello")))) {
		if err != nil {
			gotErr = err
		} else if response != nil {
			chunks++
		}
	}
	if chunks != 1 || !errors.Is(gotErr, writeErr) {
		t.Fatalf("stream result chunks=%d error=%v", chunks, gotErr)
	}

	store = &recordingStore{}
	middleware = mustMiddleware(t, store)
	nilStreamer := chat.StreamerFunc(func(context.Context, *chat.Request) iter.Seq2[*chat.ResponseDelta, error] { return nil })
	gotErr = nil
	for _, err := range middleware.Stream(nilStreamer).Stream(t.Context(), mustRequest(t, chat.NewUserMessage(chat.NewTextPart("hello")))) {
		gotErr = err
	}
	if !errors.Is(gotErr, chat.ErrNilStream) {
		t.Fatalf("nil sequence error = %v", gotErr)
	}
}

func TestMiddlewarePreservesContextCancellation(t *testing.T) {
	store := new(inmemory.Store)
	middleware := mustMiddleware(t, store)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := middleware.Call(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		t.Fatal("model called after cancellation")
		return nil, nil
	})).Call(ctx, mustRequest(t, chat.NewUserMessage(chat.NewTextPart("hello"))))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation error = %v", err)
	}
}

type recordingStore struct {
	mu         sync.Mutex
	read       []chat.Message
	writes     [][]chat.Message
	readErr    error
	writeErr   error
	readCalls  int
	writeCalls int
}

func (r *recordingStore) Read(context.Context, session.ConversationID) ([]chat.Message, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.readCalls++
	if r.readErr != nil {
		return nil, r.readErr
	}
	return cloneMessages(r.read), nil
}

func (r *recordingStore) Append(_ context.Context, batch session.Batch) (session.Receipt, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.writeCalls++
	if r.writeErr != nil {
		return session.Receipt{}, r.writeErr
	}
	messages, err := batch.Transcript().Messages()
	if err != nil {
		return session.Receipt{}, err
	}
	r.writes = append(r.writes, messages)
	return batch.Receipt(), nil
}

func (r *recordingStore) counts() (int, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.readCalls, r.writeCalls
}

func (r *recordingStore) writesSnapshot() [][]chat.Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	cloned := make([][]chat.Message, len(r.writes))
	for i := range r.writes {
		cloned[i] = cloneMessages(r.writes[i])
	}
	return cloned
}

func cloneMessages(messages []chat.Message) []chat.Message {
	cloned := make([]chat.Message, len(messages))
	for i := range messages {
		cloned[i] = messages[i].Clone()
	}
	return cloned
}

type messageKey struct {
	role chat.Role
	text string
}

func assertMessages(t *testing.T, messages []chat.Message, want ...messageKey) {
	t.Helper()
	if len(messages) != len(want) {
		t.Fatalf("messages len = %d, want %d: %#v", len(messages), len(want), messages)
	}
	for i := range want {
		if messages[i].Role != want[i].role || messages[i].Text() != want[i].text {
			t.Fatalf("messages[%d] = %s/%q, want %s/%q", i, messages[i].Role, messages[i].Text(), want[i].role, want[i].text)
		}
	}
}

func mustMiddleware(t *testing.T, store session.ReadWriter) session.Middleware {
	t.Helper()
	middleware, err := session.NewMiddleware(session.MiddlewareConfig{Reader: store, Writer: store, ConversationID: "conversation-1"})
	if err != nil {
		t.Fatal(err)
	}
	return middleware
}

func mustRequest(t *testing.T, messages ...chat.Message) *chat.Request {
	t.Helper()
	request, err := chat.NewRequest(messages...)
	if err != nil {
		t.Fatal(err)
	}
	return request
}

func response(message chat.Message) *chat.Response {
	return &chat.Response{Output: &chat.Output{Message: &message, FinishReason: chat.FinishReasonStop}}
}

func chunk(text string, finish chat.FinishReason) *chat.ResponseDelta {
	delta := &chat.ResponseDelta{FinishReason: finish}
	if text != "" {
		delta.Parts = []chat.PartDelta{chat.NewTextDelta(text)}
	}
	return delta
}

func TestMiddlewareBindsOneValidatedPartition(t *testing.T) {
	store := new(inmemory.Store)
	for _, id := range []session.ConversationID{"", " padded"} {
		if _, err := session.NewMiddleware(session.MiddlewareConfig{Reader: store, Writer: store, ConversationID: id}); !errors.Is(err, session.ErrInvalidConversationID) {
			t.Fatalf("invalid partition %q: %v", id, err)
		}
	}
	config := session.MiddlewareConfig{Reader: store, Writer: store, ConversationID: "first"}
	first, err := session.NewMiddleware(config)
	if err != nil {
		t.Fatal(err)
	}
	config.ConversationID = "second"
	second, err := session.NewMiddleware(config)
	if err != nil {
		t.Fatal(err)
	}
	model := chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		return response(chat.NewAssistantMessage(chat.NewTextPart("call"))), nil
	})
	if _, err := first.Call(model).Call(t.Context(), mustRequest(t, chat.NewUserMessage(chat.NewTextPart("first")))); err != nil {
		t.Fatal(err)
	}
	streamer := chat.StreamerFunc(func(context.Context, *chat.Request) iter.Seq2[*chat.ResponseDelta, error] {
		return func(yield func(*chat.ResponseDelta, error) bool) { yield(chunk("stream", chat.FinishReasonStop), nil) }
	})
	for _, err := range second.Stream(streamer).Stream(t.Context(), mustRequest(t, chat.NewUserMessage(chat.NewTextPart("second")))) {
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []session.ConversationID{"first", "second"} {
		messages, err := store.Read(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if len(messages) != 2 || messages[0].Text() != id.String() {
			t.Fatalf("partition %q: %#v", id, messages)
		}
	}
}

func TestMiddlewareRejectsInvalidOpenTurnsBeforeIO(t *testing.T) {
	user := chat.NewUserMessage(chat.NewTextPart("again"))
	answer := chat.NewAssistantMessage(chat.NewTextPart("done"))
	result := chat.NewToolMessage(chat.ToolResult{ID: "call-1", Name: "weather", Output: toolcontract.NewTextOutput("sunny")})
	call := chat.NewAssistantMessage(chat.NewToolCallPart(chat.ToolCall{ID: "call-1", Name: "weather"}))
	wrong := chat.NewToolMessage(chat.ToolResult{ID: "call-1", Name: "other"})
	for _, messages := range [][]chat.Message{
		{user, result},
		{user, call},
		{user, call, wrong},
		{user, call, result, result},
		{user, call, call, result},
		{user, answer, user},
		{user, answer},
		{user, user},
		{result},
		{chat.NewSystemMessage("instruction")},
	} {
		request := mustRequest(t, messages...)
		store := new(recordingStore)
		middleware := mustMiddleware(t, store)
		call := middleware.Call(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
			t.Fatal("model called with an invalid turn")
			return nil, nil
		}))
		if got, err := call.Call(t.Context(), request); got != nil || !errors.Is(err, chat.ErrInvalidRequest) || invocation.ClassifyFailure(err) != invocation.FailureNotExecuted {
			t.Fatalf("invalid turn: response=%v error=%v", got, err)
		}
		stream := middleware.Stream(chat.StreamerFunc(func(context.Context, *chat.Request) iter.Seq2[*chat.ResponseDelta, error] {
			t.Fatal("streamer called with an invalid turn")
			return nil
		}))
		failures := 0
		for delta, err := range stream.Stream(t.Context(), request) {
			failures++
			if delta != nil || !errors.Is(err, chat.ErrInvalidRequest) || invocation.ClassifyFailure(err) != invocation.FailureNotExecuted {
				t.Fatalf("invalid streaming turn: delta=%v error=%v", delta, err)
			}
		}
		if reads, writes := store.counts(); failures != 1 || reads != 0 || writes != 0 {
			t.Fatalf("failures=%d reads=%d writes=%d", failures, reads, writes)
		}
	}
}

func TestIdenticalUserTurnsRemainDistinctThroughToolContinuation(t *testing.T) {
	store := new(inmemory.Store)
	middleware := mustMiddleware(t, store)
	user := chat.NewUserMessage(chat.NewTextPart("again"))
	answer := chat.NewAssistantMessage(chat.NewTextPart("done"))
	ask := mustRequest(t, user)
	if _, err := middleware.Call(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		return response(answer), nil
	})).Call(t.Context(), ask); err != nil {
		t.Fatal(err)
	}
	call := chat.NewAssistantMessage(chat.NewToolCallPart(chat.ToolCall{ID: "call-1", Name: "weather", Arguments: "{}"}))
	if _, err := middleware.Call(chat.ModelFunc(func(_ context.Context, input *chat.Request) (*chat.Response, error) {
		assertMessages(t, input.Messages, messageKey{chat.RoleUser, "again"}, messageKey{chat.RoleAssistant, "done"}, messageKey{chat.RoleUser, "again"})
		return response(call), nil
	})).Call(t.Context(), ask); err != nil {
		t.Fatal(err)
	}
	tool := chat.NewToolMessage(chat.ToolResult{ID: "call-1", Name: "weather", Output: toolcontract.NewTextOutput("sunny")})
	want := []messageKey{{chat.RoleUser, "again"}, {chat.RoleAssistant, "done"}, {chat.RoleUser, "again"}, {chat.RoleAssistant, ""}, {chat.RoleTool, ""}}
	stream := middleware.Stream(chat.StreamerFunc(func(_ context.Context, input *chat.Request) iter.Seq2[*chat.ResponseDelta, error] {
		assertMessages(t, input.Messages, want...)
		return func(yield func(*chat.ResponseDelta, error) bool) { yield(chunk("sunny", chat.FinishReasonStop), nil) }
	}))
	for _, err := range stream.Stream(t.Context(), mustRequest(t, user, call, tool)) {
		if err != nil {
			t.Fatal(err)
		}
	}
	stored, err := store.Read(t.Context(), "conversation-1")
	if err != nil {
		t.Fatal(err)
	}
	assertMessages(t, stored, append(want, messageKey{chat.RoleAssistant, "sunny"})...)
}

func TestMiddlewareRejectsUnpairedStoredResultsBeforeGeneration(t *testing.T) {
	result := chat.NewToolMessage(chat.ToolResult{ID: "call", Name: "read"})
	store := &recordingStore{read: []chat.Message{result}}
	model := mustMiddleware(t, store).Call(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		t.Fatal("model received a result without the issuing call")
		return nil, nil
	}))
	_, err := model.Call(t.Context(), mustRequest(t, chat.NewUserMessage(chat.NewTextPart("continue"))))
	if !errors.Is(err, chat.ErrContextReplay) || invocation.ClassifyFailure(err) != invocation.FailureNotExecuted {
		t.Fatalf("invalid stored exchange: %v", err)
	}
	if reads, writes := store.counts(); reads != 1 || writes != 0 {
		t.Fatalf("reads = %d, writes = %d", reads, writes)
	}
}
