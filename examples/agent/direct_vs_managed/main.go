// Command direct_vs_managed calls a model directly and then from an agent
// process.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/Tangerg/scope/agent/interaction"
	agentrun "github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/chatclient"
)

func main() {
	if err := run(context.Background(), os.Stdout); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, output io.Writer) (err error) {
	directClient, err := chatclient.New(echoModel{prefix: "direct"})
	if err != nil {
		return err
	}
	request := &chat.Request{Messages: []chat.Message{
		chat.NewUserMessage(chat.NewTextPart("hello")),
	}}
	direct, err := directClient.Call(ctx, request)
	if err != nil {
		return err
	}

	runtime, err := agentrun.New(ctx, agentrun.Config{Store: agentrun.NewMemoryStore(), Build: "direct-managed-example"})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, runtime.Close(context.WithoutCancel(ctx))) }()
	program, err := interaction.Compile(runtime.Build(), interaction.Config{
		Name: "example.managed_echo", Description: "Return one deterministic echo.",
		Model: interaction.CallModel(echoModel{prefix: "managed"}), MaxModelCalls: agentrun.NewQuota(1),
	})
	if err != nil {
		return err
	}
	process, err := runtime.Start(ctx, program, agentrun.StartRequest[interaction.Input]{
		ID: agentrun.StartID{Scope: "example", Key: rand.Text()}, Input: interaction.Input{Messages: request.Messages},
	})
	if err != nil {
		return err
	}
	result, err := process.Await(ctx)
	if err != nil {
		return err
	}
	managed, err := result.Output()
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(output, "direct: %s\nmanaged: %s\n", direct.Text(), managed.ModelResponse.Text())
	return err
}

type echoModel struct{ prefix string }

func (e echoModel) Call(_ context.Context, request *chat.Request) (*chat.Response, error) {
	last := request.Messages[len(request.Messages)-1]
	message := chat.NewAssistantMessage(chat.NewTextPart(e.prefix + " " + last.Text()))
	return &chat.Response{Message: &message, FinishReason: chat.FinishReasonStop}, nil
}
