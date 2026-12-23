package managed_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/session"
	"github.com/Tangerg/scope/session/inmemory"
	"github.com/Tangerg/scope/session/managed"
)

func Example() {
	ctx := context.Background()
	store := new(inmemory.Store)
	logs := run.NewMemoryStore()
	model := chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
		return finalResponse(fmt.Sprintf("messages=%d", len(request.Messages))), nil
	})
	for _, id := range []session.TurnID{"first", "second"} {
		runner, runtime, err := newRunner(ctx, store, logs, model)
		if err != nil {
			panic(err)
		}
		handle, err := runner.Start(ctx, inputFor(id, "Hello"))
		if err != nil {
			panic(err)
		}
		result, err := handle.Await(ctx)
		if err != nil {
			panic(err)
		}
		output, err := result.Output()
		if err != nil {
			panic(err)
		}
		fmt.Println(output.ModelResponse.Text())
		if err = runtime.Close(ctx); err != nil {
			panic(err)
		}
	}
	page, err := store.ReadRange(ctx, "conversation", session.Range{Limit: 1})
	if err != nil {
		panic(err)
	}
	fmt.Println("First original message:", page.Messages[0].Text())
	// Output:
	// messages=1
	// messages=3
	// First original message: Hello
}

func TestTurnReconnectsAfterObservationAndCompletionAcknowledgmentLoss(t *testing.T) {
	ctx := t.Context()
	store := new(inmemory.Store)
	commits := &lostCompletion{Store: store}
	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	var invocations atomic.Int32
	runner, runtime, err := newRunner(ctx, commits, run.NewMemoryStore(), chat.ModelFunc(func(ctx context.Context, request *chat.Request) (*chat.Response, error) {
		if invocations.Add(1) == 1 {
			close(started)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
			}
		}
		return finalResponse(request.Messages[len(request.Messages)-1].Text()), nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtime.Close(context.Background()) })
	intent := inputFor("first", "Original")
	if _, startErr := runner.Recover(ctx, intent.Key); !errors.Is(startErr, session.ErrTurnNotFound) {
		t.Fatalf("recovery before admission = %v", startErr)
	}
	first, err := runner.Start(ctx, intent)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-started:
	}
	if _, startErr := runner.Start(ctx, inputFor("second", "Concurrent")); !errors.Is(startErr, session.ErrTurnInProgress) {
		t.Fatalf("parallel turn = %v", startErr)
	}
	if _, startErr := runner.Start(ctx, inputFor("first", "Changed")); !errors.Is(startErr, session.ErrTurnConflict) {
		t.Fatalf("changed input = %v", startErr)
	}
	disconnected, cancel := context.WithCancel(ctx)
	cancel()
	if _, awaitErr := first.Await(disconnected); !errors.Is(awaitErr, context.Canceled) {
		t.Fatalf("disconnected wait = %v", awaitErr)
	}
	second, err := runner.Start(ctx, intent)
	if err != nil || first.RuntimeHandle().ID() != second.RuntimeHandle().ID() {
		t.Fatalf("reconnect = %v, %v", second, err)
	}
	release <- struct{}{}
	if _, awaitErr := second.Await(ctx); !errors.Is(awaitErr, errLostCompletion) {
		t.Fatalf("first completion = %v", awaitErr)
	}
	third, err := runner.Recover(ctx, intent.Key)
	if err != nil {
		t.Fatal(err)
	}
	result, err := third.Await(ctx)
	if err != nil || !result.Valid() || invocations.Load() != 1 {
		t.Fatalf("repeated completion = %v, %v, calls=%d", result, err, invocations.Load())
	}
	if _, startErr := runner.Start(ctx, intent); startErr != nil {
		t.Fatal(startErr)
	}
	messages, err := store.Read(ctx, intent.Key.Conversation)
	if err != nil || len(messages) != 2 || messages[0].Text() != "Original" || messages[1].Text() != "Original" {
		t.Fatalf("committed messages = %v, %v", messages, err)
	}
}

func TestMissingTerminalRunCannotBecomeANewExecution(t *testing.T) {
	var invocations atomic.Int32
	ctx := t.Context()
	turns, logs := new(inmemory.Store), &retiringLog{MemoryStore: run.NewMemoryStore()}
	model := chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		invocations.Add(1)
		return finalResponse("done"), nil
	})
	original, first, err := newRunner(ctx, turns, logs, model)
	if err != nil {
		t.Fatal(err)
	}
	intent := inputFor("finished", "Once")
	handle, err := original.Start(ctx, intent)
	if err != nil {
		t.Fatal(err)
	}
	if _, waitErr := handle.Await(ctx); waitErr != nil {
		t.Fatal(waitErr)
	}
	if closeErr := first.Close(ctx); closeErr != nil {
		t.Fatal(closeErr)
	}
	runner, runtime, err := newRunner(ctx, turns, logs, model)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtime.Close(context.Background()) })
	logs.retireAfterLoad = true
	again, err := runner.Start(ctx, intent)
	if err != nil {
		t.Fatal(err)
	}
	if _, waitErr := again.Await(ctx); !errors.Is(waitErr, run.ErrTreeNotFound) || invocations.Load() != 1 {
		t.Fatalf("log retired while reconnecting: %v, calls=%d", waitErr, invocations.Load())
	}
	if _, recoverErr := runner.Recover(ctx, intent.Key); !errors.Is(recoverErr, run.ErrTreeNotFound) {
		t.Fatalf("recovered a missing log: %v", recoverErr)
	}
	if _, startErr := runner.Start(ctx, intent); !errors.Is(startErr, run.ErrTreeNotFound) || invocations.Load() != 1 {
		t.Fatalf("retired run started again: %v, calls=%d", startErr, invocations.Load())
	}
}

func TestRecoverChecksTheAdmittedProgramAndStartScope(t *testing.T) {
	ctx := t.Context()
	runtime, err := run.New(ctx, run.Config{Build: "fixture", Store: run.NewMemoryStore()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtime.Close(context.Background()) })
	model := chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		return finalResponse("done"), nil
	})
	compile := func(name string) run.Program[interaction.Input, interaction.Output] {
		t.Helper()
		program, compileErr := interaction.Compile(runtime.Build(), interaction.Config{
			Name: name, Description: "Answer one turn.", Model: interaction.CallModel(model),
		})
		if compileErr != nil {
			t.Fatal(compileErr)
		}
		return program
	}
	cfg := managed.RunnerConfig{Turns: new(inmemory.Store), Runtime: runtime, Program: compile("chat"), StartScope: "first"}
	other := compile("other")
	runner, err := managed.NewRunner(cfg)
	if err != nil {
		t.Fatal(err)
	}
	input := inputFor("one", "Original")
	handle, err := runner.Start(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = handle.Await(ctx); err != nil {
		t.Fatal(err)
	}
	wrongScope, wrongProgram := cfg, cfg
	wrongScope.StartScope = "second"
	wrongProgram.Program = other
	for _, config := range []managed.RunnerConfig{wrongScope, wrongProgram} {
		foreign, err := managed.NewRunner(config)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = foreign.Recover(ctx, input.Key); !errors.Is(err, session.ErrTurnConflict) {
			t.Fatalf("foreign recovery = %v", err)
		}
	}
}

type retiringLog struct {
	*run.MemoryStore
	retireAfterLoad bool
}

func (r *retiringLog) Load(ctx context.Context, id run.ProcessID) (run.Log, bool, error) {
	log, found, err := r.MemoryStore.Load(ctx, id)
	if r.retireAfterLoad {
		r.MemoryStore = run.NewMemoryStore()
		r.retireAfterLoad = false
	}
	return log, found, err
}

var errLostCompletion = errors.New("completion acknowledgment lost")

type lostCompletion struct {
	*inmemory.Store
	called bool
}

func (l *lostCompletion) CompleteTurn(ctx context.Context, key session.TurnKey, completion session.TurnCompletion) error {
	if err := l.Store.CompleteTurn(ctx, key, completion); err != nil {
		return err
	}
	if !l.called {
		l.called = true
		return errLostCompletion
	}
	return nil
}

func TestTurnsWithTheSameJoinedIdentityRunSeparately(t *testing.T) {
	ctx := t.Context()
	runner, runtime, err := newRunner(ctx, new(inmemory.Store), run.NewMemoryStore(), chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
		return finalResponse(request.Messages[len(request.Messages)-1].Text()), nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtime.Close(context.Background()) })
	started := make(map[run.ProcessID]session.TurnKey)
	for _, key := range []session.TurnKey{{Conversation: "ab", ID: "c"}, {Conversation: "a", ID: "bc"}} {
		handle, startErr := runner.Start(ctx, managed.Input{Key: key, User: chat.NewUserMessage(chat.NewTextPart("hello"))})
		if startErr != nil {
			t.Fatal(startErr)
		}
		root := handle.RuntimeHandle().ID()
		if other, taken := started[root]; taken {
			t.Fatalf("turns %v and %v share the run %v", other, key, root)
		}
		started[root] = key
		if _, awaitErr := handle.Await(ctx); awaitErr != nil {
			t.Fatal(awaitErr)
		}
	}
}

func newRunner(ctx context.Context, store session.TurnStore, logs run.Store, model chat.Model) (*managed.Runner, *run.Runtime, error) {
	runtime, err := run.New(ctx, run.Config{Build: "session-fixture", Store: logs})
	if err != nil {
		return nil, nil, err
	}
	program, err := interaction.Compile(runtime.Build(), interaction.Config{Name: "conversation", Description: "Answer one conversation turn.", Model: interaction.CallModel(model)})
	if err != nil {
		_ = runtime.Close(ctx)
		return nil, nil, err
	}
	runner, err := managed.NewRunner(managed.RunnerConfig{Turns: store, Runtime: runtime, Program: program, StartScope: "session-fixture"})
	return runner, runtime, err
}

func inputFor(id session.TurnID, text string) managed.Input {
	return managed.Input{Key: session.TurnKey{Conversation: "conversation", ID: id}, User: chat.NewUserMessage(chat.NewTextPart(text))}
}

func finalResponse(text string) *chat.Response {
	return &chat.Response{Message: new(chat.NewAssistantMessage(chat.NewTextPart(text))), FinishReason: chat.FinishReasonStop}
}

func TestNewRunnerRejectsAnIncompleteConfiguration(t *testing.T) {
	ctx := t.Context()
	runtime, err := run.New(ctx, run.Config{Build: "fixture", Store: run.NewMemoryStore()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtime.Close(context.Background()) })
	for _, config := range []managed.RunnerConfig{
		{},
		{Turns: new(inmemory.Store), Runtime: runtime, StartScope: "fixture"},
	} {
		if _, err := managed.NewRunner(config); !errors.Is(err, managed.ErrInvalidConfig) {
			t.Errorf("incomplete configuration = %v", err)
		}
	}
}
