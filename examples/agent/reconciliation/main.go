package main

import (
	"context"
	"crypto/rand"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

const (
	exampleBuild          = "example.reconciliation.v1"
	exampleTimeout        = 10 * time.Second
	runtimeCleanupTimeout = 5 * time.Second
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleTimeout)
	defer cancel()
	if err := runExample(ctx, os.Stdout); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runExample(ctx context.Context, output io.Writer) error {
	for _, scenario := range []struct {
		name         string
		reject       bool
		availability queryAvailability
	}{
		{name: "confirmed"},
		{name: "rejected", reject: true},
		{name: "missing", availability: queryMissing},
		{name: "unavailable", availability: queryUnavailable},
	} {
		result, err := runScenario(ctx, &remoteLedger{reject: scenario.reject, availability: scenario.availability})
		if err != nil {
			return fmt.Errorf("%s: %w", scenario.name, err)
		}
		inspection, err := result.Head.Inspect()
		if err != nil {
			return err
		}
		root, found := inspection.Process(inspection.Root)
		if !found {
			return errors.New("example: root absent from committed log")
		}
		unknown := len(unknownRequests(inspection))
		message, err := receiptMessage(root)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(output, "%s: %s unknown=%d writes=%d attempts=%d model_calls=%d result=%q reason=%q\n",
			scenario.name, root.Status, unknown, result.Remote.Writes, result.Remote.Attempts,
			result.ModelCalls, message, result.Reason); err != nil {
			return err
		}
	}
	return nil
}

type scenarioResult struct {
	Before     run.Log
	Head       run.Log
	Request    run.EffectRequest
	Remote     ledgerReport
	ModelCalls int32
	Reason     string
}

func receiptMessage(root run.ProcessInspection) (string, error) {
	payload, completed := root.Termination.Output()
	if !completed {
		return "", nil
	}
	output, err := payload.Decode[interaction.Output]()
	if err != nil {
		return "", err
	}
	if output.ModelResponse == nil {
		return "", errors.New("example: missing receipt report")
	}
	return output.ModelResponse.Text(), nil
}

func runScenario(ctx context.Context, remote *remoteLedger) (result scenarioResult, runErr error) {
	model := &receiptModel{}
	store := run.NewMemoryStore()
	config := run.Config{Store: store, Build: exampleBuild, CheckpointInterval: 1}
	runtime, err := run.New(ctx, config)
	if err != nil {
		return result, err
	}
	defer func() { runErr = errors.Join(runErr, closeRuntime(ctx, runtime)) }()
	program, err := newProgram(runtime.Build(), remote, model)
	if err != nil {
		return result, err
	}
	root, err := runtime.Start(ctx, program, run.StartRequest[interaction.Input]{
		ID:    run.StartID{Scope: "example", Key: rand.Text()},
		Input: interaction.Input{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("Record one release note and report its receipt."))}},
	})
	if err != nil {
		return result, err
	}
	request, err := awaitUnknown(ctx, runtime, root.ID())
	if err != nil {
		return result, err
	}
	if closeErr := closeRuntime(ctx, runtime); closeErr != nil {
		return result, closeErr
	}
	before, err := runtime.History(ctx, root.ID())
	if err != nil {
		return result, err
	}
	replacement, err := run.New(ctx, config)
	if err != nil {
		return result, err
	}
	defer func() { runErr = errors.Join(runErr, closeRuntime(ctx, replacement)) }()
	restoredProgram, err := newProgram(replacement.Build(), remote, model)
	if err != nil {
		return result, err
	}
	restored, err := replacement.Recover(ctx, restoredProgram, root.ID())
	if err != nil {
		return result, err
	}
	resolved, reason, err := reconcile(ctx, remote.lookup, restoredProgram, request, restored)
	if err != nil {
		return result, err
	}
	if !resolved {
		if cancelErr := restored.Cancel(ctx, run.Cancellation{Target: restored.ID(), Reason: reason}); cancelErr != nil {
			return result, cancelErr
		}
	}
	if _, awaitErr := restored.Await(ctx); awaitErr != nil {
		return result, awaitErr
	}
	head, err := replacement.History(ctx, root.ID())
	if err != nil {
		return result, err
	}
	return scenarioResult{Before: before, Head: head, Request: request, Remote: remote.report(), ModelCalls: model.calls.Load(), Reason: reason}, nil
}

func awaitUnknown(ctx context.Context, runtime *run.Runtime, root run.ProcessID) (run.EffectRequest, error) {
	for inspection, err := range runtime.Watch(ctx, root) {
		if err != nil {
			return run.EffectRequest{}, err
		}
		requests := unknownRequests(inspection)
		switch len(requests) {
		case 0:
			continue
		case 1:
			return requests[0], nil
		default:
			return run.EffectRequest{}, errors.New("example: expected exactly one Unknown")
		}
	}
	return run.EffectRequest{}, errors.New("example: interaction exited without its uncertain receipt")
}

func unknownRequests(inspection run.TreeInspection) []run.EffectRequest {
	var requests []run.EffectRequest
	for _, process := range inspection.Processes {
		for _, effect := range process.PendingEffects {
			if effect.Outcome.Status() == run.SettlementStatusUnknown {
				requests = append(requests, effect.Request)
			}
		}
	}
	return requests
}

func reconcile(ctx context.Context, lookup func(context.Context, tool.IdempotencyKey) (receipt, bool, error), program run.Program[interaction.Input, interaction.Output], request run.EffectRequest, owner *run.Handle[interaction.Output]) (bool, string, error) {
	invocation, err := interaction.ToolInvocationFromRequest(request)
	if err != nil {
		return false, "", err
	}
	outcome, found, err := lookup(ctx, invocation.IdempotencyKey())
	if err != nil {
		return false, err.Error(), nil
	}
	if !found {
		return false, "remote receipt not found; outcome unresolved", nil
	}
	var input note
	if decodeErr := jsonv2.Unmarshal([]byte(invocation.ToolCall().Arguments), &input, jsonv2.RejectUnknownMembers(true)); decodeErr != nil {
		return false, "", decodeErr
	}
	if outcome.IdempotencyKey != invocation.IdempotencyKey() || outcome.Note != input {
		return false, "", errors.New("example: remote receipt does not match the original write")
	}
	disposition, text := interaction.ResultRejected, "write denied"
	if outcome.Accepted {
		disposition, text = interaction.ResultSucceeded, "stored:"+outcome.Note.Text
	}
	settlement, err := interaction.SettleToolResult(program, request, tool.Result{Output: tool.NewTextOutput(text)}, disposition)
	if err != nil {
		return false, "", err
	}
	if err := owner.ResolveUnknownEffect(ctx, request.ID(), settlement); err != nil {
		return false, "", err
	}
	return true, "", nil
}

func closeRuntime(ctx context.Context, runtime *run.Runtime) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), runtimeCleanupTimeout)
	defer cancel()
	return runtime.Close(cleanup)
}
