// Command composition runs one program as a root and as a child of an agent
// that is composed of a workflow and an interaction.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/workflow"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/chatclient"
)

const (
	compositionChildBudgetSteps     = 20
	compositionChildBudgetEffects   = 20
	compositionChildBudgetMessages  = 40
	compositionBranchBudgetSteps    = 40
	compositionBranchBudgetEffects  = 40
	compositionBranchBudgetMessages = 80
	compositionMaxModelCalls        = 1
)

const (
	compositionLocalIndex = iota
	compositionModelIndex
)

const uppercaseName = "example.uppercase"

const compositionName = "example.composition"

func main() {
	if err := runExample(context.Background(), os.Stdout); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runExample(ctx context.Context, output io.Writer) (err error) {
	runtime, err := run.New(ctx, run.Config{Build: "example-composition", Store: run.NewMemoryStore()})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, runtime.Close(context.WithoutCancel(ctx))) }()

	localProgram, err := newUppercaseProgram(runtime.Build())
	if err != nil {
		return err
	}
	modelProgram, err := newModelProgram(runtime.Build())
	if err != nil {
		return err
	}
	compositionProgram, err := newCompositionProgram(runtime.Build(), localProgram, modelProgram)
	if err != nil {
		return err
	}

	embeddedHandle, err := runtime.Start(ctx, localProgram, run.StartRequest[textInput]{ID: run.StartID{Scope: "example", Key: "embedded"}, Input: textInput{Text: "embedded"}})
	if err != nil {
		return err
	}
	embeddedResult, err := embeddedHandle.Await(ctx)
	if err != nil {
		return err
	}
	embedded, err := embeddedResult.Output()
	if err != nil {
		return err
	}

	compositionHandle, err := runtime.Start(ctx, compositionProgram, run.StartRequest[compositionInput]{ID: run.StartID{Scope: "example", Key: "composition"}, Input: compositionInput{Prompt: "composition"}})
	if err != nil {
		return err
	}
	compositionResult, err := compositionHandle.Await(ctx)
	if err != nil {
		return err
	}
	composed, err := compositionResult.Output()
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(
		output, "embedded: %s\ncomposed: %s | %s\n",
		embedded.Text, composed.Local, composed.Model,
	)
	return err
}

type textInput struct {
	Text string `json:"text"`
}

type textOutput struct {
	Text string `json:"text"`
}

func newUppercaseProgram(build run.Build) (run.Program[textInput, textOutput], error) {
	stage, err := workflow.Transform("uppercase", func(input textInput) (textOutput, error) {
		return textOutput{Text: strings.ToUpper(input.Text)}, nil
	})
	if err != nil {
		return run.Program[textInput, textOutput]{}, err
	}
	return workflow.Compile[textInput, textOutput](build, workflow.Config{
		Name: uppercaseName, Description: "Return input text in uppercase.",
		Stages: []workflow.Stage{stage}, Revision: "uppercase-v1",
	})
}

func newModelProgram(build run.Build) (run.Program[interaction.Input, interaction.Output], error) {
	client, err := chatclient.New(compositionModel{})
	if err != nil {
		return run.Program[interaction.Input, interaction.Output]{}, err
	}
	return interaction.Compile(build, interaction.Config{
		Name:          "example.composition_model",
		Description:   "Return one deterministic composition response.",
		MaxModelCalls: run.NewQuota(compositionMaxModelCalls),
		Model:         interaction.CallModel(client),
	})
}

type compositionInput struct {
	Prompt string `json:"prompt"`
}

type compositionOutput struct {
	Local string `json:"local"`
	Model string `json:"model"`
}

func newCompositionProgram(build run.Build, local run.Program[textInput, textOutput], model run.Program[interaction.Input, interaction.Output]) (run.Program[compositionInput, compositionOutput], error) {
	var zero run.Program[compositionInput, compositionOutput]
	if !local.Valid() || !model.Valid() {
		return zero, run.ErrInvalidProgram
	}
	leafBudget := run.Budget{
		Steps: run.NewQuota(compositionChildBudgetSteps), Effects: run.NewQuota(compositionChildBudgetEffects),
		Messages: run.NewQuota(compositionChildBudgetMessages),
	}
	localBranch, err := workflow.Adapt(build, workflow.AdaptConfig{
		Name: "example.composition.local", Description: "Adapt a pure Program to the composition's input and text output.",
		Revision: "composition-local-branch-v1", Budget: leafBudget,
	}, local, func(input compositionInput) (textInput, error) {
		return textInput{Text: input.Prompt}, nil
	}, func(output textOutput) (string, error) {
		return output.Text, nil
	})
	if err != nil {
		return zero, err
	}
	modelBranch, err := workflow.Adapt(build, workflow.AdaptConfig{
		Name: "example.composition.model", Description: "Render model input, invoke it, and decode its output.",
		Revision: "composition-model-branch-v1", Budget: leafBudget,
	}, model, func(input compositionInput) (interaction.Input, error) {
		return interaction.Input{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart(input.Prompt))}}, nil
	}, func(output interaction.Output) (string, error) {
		return chatclient.Text().Decode(output.ModelResponse)
	})
	if err != nil {
		return zero, err
	}
	branchBudget := run.Budget{
		Steps: run.NewQuota(compositionBranchBudgetSteps), Effects: run.NewQuota(compositionBranchBudgetEffects),
		Messages: run.NewQuota(compositionBranchBudgetMessages),
	}
	branches := []workflow.Branch{
		compositionLocalIndex: {ID: "local", Child: run.ChildBinding{Program: localBranch.Erase(), Budget: branchBudget}},
		compositionModelIndex: {ID: "model", Child: run.ChildBinding{Program: modelBranch.Erase(), Budget: branchBudget}},
	}
	fork, err := workflow.Fork(workflow.ForkConfig[compositionInput, string, compositionOutput]{
		ID: "compose", MaxConcurrency: uint32(len(branches)), Branches: branches,
		Reduce: func(_ compositionInput, results []string) (compositionOutput, error) {
			return compositionOutput{Local: results[compositionLocalIndex], Model: results[compositionModelIndex]}, nil
		},
	})
	if err != nil {
		return zero, err
	}
	return workflow.Compile[compositionInput, compositionOutput](build, workflow.Config{
		Name: compositionName, Description: "Compose local and model children under one managed Workflow.",
		Revision: "composition-v1", Stages: []workflow.Stage{fork},
	})
}

type compositionModel struct{}

func (compositionModel) Call(_ context.Context, request *chat.Request) (*chat.Response, error) {
	if len(request.Messages) == 0 {
		return nil, errors.New("composition model requires one message")
	}
	message := chat.NewAssistantMessage(chat.NewTextPart("model: " + request.Messages[len(request.Messages)-1].Text()))
	return &chat.Response{Message: &message, FinishReason: chat.FinishReasonStop}, nil
}
