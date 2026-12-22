package main

import (
	"bytes"
	"context"
	"errors"
	"testing"

	agentrun "github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
	"github.com/Tangerg/scope/core/chat"
)

const testBuild = "example-test"

// newTestRuntime returns a memory-backed Runtime that closes when the test ends.
func newTestRuntime(t *testing.T, config agentrun.Config) *agentrun.Runtime {
	t.Helper()
	if config.Store == nil {
		config.Store = agentrun.NewMemoryStore()
	}
	if config.Build == "" {
		config.Build = testBuild
	}
	runtime, err := agentrun.New(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := runtime.Close(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	return runtime
}

func compositionValue[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func compositionTurn(step uint64, messages ...agentrun.Message) agentrun.Turn {
	return agentrun.Turn{Process: compositionValue(agentrun.ParseProcessID("composition-test")), Step: step, Messages: compositionValue(agentrun.NewInbox(messages...))}
}

func TestRun(t *testing.T) {
	var output bytes.Buffer
	if err := run(t.Context(), &output); err != nil {
		t.Fatal(err)
	}
	const want = "embedded: EMBEDDED\ncomposed: COMPOSITION | model: composition\n"
	if output.String() != want {
		t.Fatalf("output=%q, want %q", output.String(), want)
	}
}

func TestRunHonorsCancellationBeforeExecution(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var output bytes.Buffer
	if err := run(ctx, &output); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if output.Len() != 0 {
		t.Fatal("canceled invocation published output")
	}
}

func TestUppercaseExecutionRejectsInvalidAdvancement(t *testing.T) {
	program := compositionValue(newUppercaseProgram(newTestRuntime(t, agentrun.Config{}).Compiler()))
	input := compositionValue(agentrun.EncodePayload(textInput{Text: "once"}))
	execution := compositionValue(program.Definition().Start(input))
	if _, err := execution.Step(t.Context(), compositionTurn(1, compositionValue(agentrun.NewSignal(agentrun.SignalConfig{ID: compositionValue(agentrun.ParseSignalID("unexpected")), Payload: input})))); !errors.Is(err, agentrun.ErrInvalidMessage) {
		t.Fatal(err)
	}
	runtest.RunDefinitionConformance(t, runtest.DefinitionConformanceConfig{Definition: program.Definition(), Input: input, InitialTurn: compositionTurn(1)})
	transition := compositionValue(execution.Step(t.Context(), compositionTurn(1)))
	if transition.Kind() != agentrun.TransitionKindComplete {
		t.Fatal(transition.Kind())
	}
}

func TestCompositionRejectsForeignBuildsInEitherBranch(t *testing.T) {
	compiler := newTestRuntime(t, agentrun.Config{}).Compiler()
	foreign := newTestRuntime(t, agentrun.Config{Build: "other-deployment"}).Compiler()
	local, model := compositionValue(newUppercaseProgram(compiler)), compositionValue(newModelProgram(compiler))
	if program, err := newCompositionProgram(compiler, compositionValue(newUppercaseProgram(foreign)), model); !errors.Is(err, agentrun.ErrInvalidProgram) || program.Valid() {
		t.Fatalf("foreign local branch: program=%v error=%v", program.ProgramRef(), err)
	}
	if program, err := newCompositionProgram(compiler, local, compositionValue(newModelProgram(foreign))); !errors.Is(err, agentrun.ErrInvalidProgram) || program.Valid() {
		t.Fatalf("foreign model branch: program=%v error=%v", program.ProgramRef(), err)
	}
}

func TestCompositionRejectsAnInvalidBranch(t *testing.T) {
	compiler := newTestRuntime(t, agentrun.Config{}).Compiler()
	if _, err := newCompositionProgram(compiler, agentrun.Program[textInput, textOutput]{}, compositionValue(newModelProgram(compiler))); !errors.Is(err, agentrun.ErrInvalidProgram) {
		t.Fatal(err)
	}
}

func TestCompositionRejectsUnaddressedInputAtAdmission(t *testing.T) {
	runtime := newTestRuntime(t, agentrun.Config{})
	local := compositionValue(newUppercaseProgram(runtime.Compiler()))
	model := compositionValue(newModelProgram(runtime.Compiler()))
	program := compositionValue(newCompositionProgram(runtime.Compiler(), local, model))
	handle := compositionValue(runtime.Start(t.Context(), program, agentrun.StartRequest[compositionInput]{ID: agentrun.StartID{Scope: "test", Key: t.Name()}, Input: compositionInput{Prompt: "work"}}))
	signal := compositionValue(agentrun.NewSignal(agentrun.SignalConfig{ID: compositionValue(agentrun.ParseSignalID("unsolicited")), Payload: compositionValue(agentrun.EncodePayload("message"))}))
	if _, err := handle.DeliverSignals(t.Context(), signal); err == nil {
		t.Fatal("workflow admitted undeclared external input")
	}
	output := compositionValue(handle.Await(t.Context()))
	if _, err := output.Output(); err != nil {
		t.Fatal(err)
	}
}

func TestCompositionRejectsMissingModelInputWithoutPublishingOutput(t *testing.T) {
	response, err := (compositionModel{}).Call(t.Context(), &chat.Request{})
	if response != nil || err == nil {
		t.Fatalf("response=%+v error=%v", response, err)
	}
}
