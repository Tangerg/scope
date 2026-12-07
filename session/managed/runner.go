package managed

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/session"
)

type RunnerConfig struct {
	Turns   session.TurnStore
	Runtime *run.Runtime
	Program run.Program[interaction.Input, interaction.Output]
	// StartScope separates independent turn stores sharing a Runtime log.
	StartScope string
}

type Runner struct {
	config     RunnerConfig
	projection *interaction.HistoryProjection
}

func NewRunner(config RunnerConfig) (*Runner, error) {
	if lo.IsNil(config.Turns) || config.Runtime == nil || !config.Program.Valid() || !(run.StartID{Scope: config.StartScope, Key: "turn"}).Valid() {
		return nil, fmt.Errorf("session/managed: runner requires a store, Runtime, program and valid start scope")
	}
	projection, err := interaction.NewHistoryProjection(config.Program)
	if err != nil {
		return nil, err
	}
	return &Runner{config: config, projection: projection}, nil
}

type Input struct {
	Conversation session.ConversationID
	Turn         session.TurnID
	System       []chat.Message
	User         chat.Message
	Options      chat.Options
}

// Start admits or reconnects to the same turn. The Host retains the associated
// Runtime log while this turn identity is available for reconnection.
func (r *Runner) Start(ctx context.Context, input Input) (*Handle, error) {
	start, request := r.request(input)
	turn, err := r.config.Turns.BeginTurn(ctx, request)
	if err != nil {
		return nil, err
	}
	if checkErr := turn.Matches(request); checkErr != nil {
		return nil, checkErr
	}
	if turn.CompletionDigest != "" {
		if _, lookupErr := r.config.Runtime.Inspect(ctx, start.Root()); lookupErr != nil {
			return nil, lookupErr
		}
	}
	modelInput := turn.Input()
	handle, err := r.config.Runtime.Start(ctx, r.config.Program, run.StartRequest[interaction.Input]{
		ID: start, Input: interaction.Input{Messages: modelInput.Messages, Options: modelInput.Options},
	})
	if err != nil {
		return nil, err
	}
	return &Handle{runner: r, turn: turn, run: handle}, nil
}

// Recover acquires a new writer for an existing run. Call it when the Host has
// established that another writer should be superseded.
func (r *Runner) Recover(ctx context.Context, input Input) (*Handle, error) {
	start, request := r.request(input)
	if err := request.Validate(); err != nil {
		return nil, err
	}
	turn, err := r.config.Turns.LoadTurn(ctx, input.Conversation, input.Turn)
	if err != nil {
		return nil, err
	}
	if checkErr := turn.Matches(request); checkErr != nil {
		return nil, checkErr
	}
	handle, err := r.config.Runtime.Recover(ctx, r.config.Program, start.Root())
	if err != nil {
		return nil, err
	}
	return &Handle{runner: r, turn: turn, run: handle}, nil
}

func (r *Runner) request(input Input) (run.StartID, session.TurnRequest) {
	// Accepted identifiers exclude controls, so NUL separates the two values
	// without introducing a second serialization contract for identity.
	digest := sha256.Sum256([]byte(string(input.Conversation) + "\x00" + string(input.Turn)))
	start := run.StartID{Scope: r.config.StartScope, Key: hex.EncodeToString(digest[:])}
	return start, session.TurnRequest{
		Conversation: input.Conversation, ID: input.Turn, RunRef: start.Root().String(), Binding: r.config.Program.ProgramRef().String(),
		System: input.System, User: input.User, Options: input.Options,
	}
}

type Handle struct {
	runner *Runner
	turn   session.Turn
	run    *run.Handle[interaction.Output]
}

// RuntimeHandle gives the Host access to the same run's waits and events.
func (h *Handle) RuntimeHandle() *run.Handle[interaction.Output] { return h.run }

// Await waits for the run and confirms its immutable transcript. Canceling ctx
// stops the caller's observation and leaves the turn available for reconnection.
func (h *Handle) Await(ctx context.Context) (run.Result[interaction.Output], error) {
	result, err := h.run.Await(ctx)
	if err != nil {
		return result, err
	}
	completion := session.TurnCompletion{Conversation: h.turn.Conversation, ID: h.turn.ID, RunRef: result.ProcessID().String()}
	if _, succeeded := result.Termination().Output(); succeeded {
		log, err := h.runner.config.Runtime.History(ctx, result.ProcessID())
		if err != nil {
			return result, err
		}
		completion.Messages, err = h.runner.projection.ToolTranscript(log, result.ProcessID())
		if err != nil {
			return result, err
		}
		output, err := result.Output()
		if err != nil {
			return result, err
		}
		if output.ModelResponse != nil {
			completion.Messages = append(completion.Messages, *output.ModelResponse.Output.Message)
		}
	}
	return result, h.runner.config.Turns.CompleteTurn(ctx, completion)
}
