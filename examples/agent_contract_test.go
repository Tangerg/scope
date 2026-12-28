package examples_test

import (
	"context"
	"crypto/rand"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Tangerg/scope/agent/coordination"
	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/operation"
	"github.com/Tangerg/scope/agent/planning"
	"github.com/Tangerg/scope/agent/planning/goap"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/workflow"
	"github.com/Tangerg/scope/core/chat"
)

const contractBuild = "cross-strategy-contract"

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func contractInteraction(build run.Build, config interaction.Config, model chat.Model) run.Program[interaction.Input, interaction.Output] {
	config.Model = interaction.CallModel(model)
	return must(interaction.Compile(build, config))
}

func contractText(text string) *chat.Response {
	return &chat.Response{Message: new(chat.NewAssistantMessage(chat.NewTextPart(text))), FinishReason: chat.FinishReasonStop}
}

func contractToolCall(name, arguments string) *chat.Response {
	return &chat.Response{Message: new(chat.NewAssistantMessage(chat.NewToolCallPart(chat.ToolCall{ID: "call", Name: name, Arguments: arguments}))), FinishReason: chat.FinishReasonToolCalls}
}

func awaitContractRecord(ctx context.Context, t *testing.T, runtime *run.Runtime, root run.ProcessID, matches func(run.Record) bool) run.Entry {
	t.Helper()
	for entry, err := range runtime.Follow(ctx, root, 0) {
		if err != nil {
			t.Fatal(err)
		}
		if matches(entry.Record) {
			return entry
		}
	}
	t.Fatal("root ended before the required committed record")
	return run.Entry{}
}

func TestStrategiesDrainCanceledUnknownDelegateSubtrees(t *testing.T) {
	for _, strategy := range []struct {
		name   string
		parent contractParent
	}{
		{"interaction", interactionParent},
		{"planning", planningParent},
	} {
		t.Run(strategy.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			store := run.NewMemoryStore()
			runtime := must(run.New(ctx, run.Config{Store: store, Build: contractBuild}))
			defer runtime.Close(context.WithoutCancel(ctx))
			build := runtime.Build()
			gate := must(coordination.CompileInputGate[string, string](build, coordination.InputGateConfig{Name: "contract.gate", Description: "Wait for explicit completion."}))
			var loserCalls, parentTurns atomic.Int32
			delegate := contractRace(build, gate, &loserCalls)
			program, input := strategy.parent(build, run.ChildBinding{
				Program: delegate.Erase(),
				Budget:  run.Budget{Steps: run.NewQuota(96), Effects: run.NewQuota(80), Messages: run.NewQuota(96)},
			}, &parentTurns)

			handle := must(runtime.Start(ctx, program, run.StartRequest[run.Payload]{ID: run.StartID{Scope: "test", Key: rand.Text()}, Input: input}))
			unknown := awaitContractRecord(ctx, t, runtime, handle.ID(), func(record run.Record) bool {
				settled, ok := record.(run.EffectSettled)
				return ok && settled.Outcome.Status() == run.SettlementStatusUnknown
			}).Record.(run.EffectSettled)
			awaitContractRecord(ctx, t, runtime, handle.ID(), func(record run.Record) bool {
				step, ok := record.(run.Stepped)
				return ok && len(step.Transition.Waits()) > 0
			})
			answerContractGate(ctx, t, runtime, handle.ID(), gate.Ref())
			lost, _ := unknown.ID.Process.Parent()
			awaitContractRecord(ctx, t, runtime, handle.ID(), func(record run.Record) bool {
				control, ok := record.(run.ChildCanceled)
				return ok && control.Process == lost
			})
			result := must(handle.Await(ctx))
			if result.Termination().Status() != run.StatusCompleted || parentTurns.Load() != 2 || loserCalls.Load() != 1 {
				t.Fatalf("drained result=%v root=%d loser=%d", result.Termination(), parentTurns.Load(), loserCalls.Load())
			}
			log, found, err := store.Load(ctx, handle.ID())
			if err != nil || !found {
				t.Fatal(found, err)
			}
			checkContractDrain(t, log, unknown.ID, delegate.Ref())
		})
	}
}

// contractRace runs two branches. The first waits for the gate and wins, the
// second loses the outcome of a model call.
func contractRace(build run.Build, gate run.Program[string, string], loserCalls *atomic.Int32) run.Program[struct{}, string] {
	model := contractInteraction(build, interaction.Config{Name: "contract.model", Description: "Retain an unknown remote outcome.", MaxModelCalls: run.NewQuota(1)}, chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		loserCalls.Add(1)
		return nil, errors.New("remote result lost")
	}))
	leafBudget := run.Budget{Steps: run.NewQuota(16), Effects: run.NewQuota(8), Messages: run.NewQuota(16)}
	branchBudget := run.Budget{Steps: run.NewQuota(32), Effects: run.NewQuota(24), Messages: run.NewQuota(32)}
	winner := must(workflow.Adapt(build, workflow.AdaptConfig{Name: "contract.winner", Description: "Return the answer of the gate.", Revision: "gate", Budget: leafBudget}, gate,
		func(struct{}) (string, error) { return "finish", nil },
		func(answer string) (string, error) { return answer, nil },
	))
	loser := must(workflow.Adapt(build, workflow.AdaptConfig{Name: "contract.loser", Description: "Return what the model said.", Revision: "model", Budget: leafBudget}, model,
		func(struct{}) (interaction.Input, error) {
			return interaction.Input{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("run"))}}, nil
		},
		func(interaction.Output) (string, error) { return "", errors.New("the lost model call completed") },
	))
	race := must(workflow.First(workflow.FirstConfig{ID: "race", MaxConcurrency: 2, Branches: []workflow.Branch{
		{ID: "winner", Child: run.ChildBinding{Program: winner.Erase(), Budget: branchBudget}},
		{ID: "loser", Child: run.ChildBinding{Program: loser.Erase(), Budget: branchBudget}},
	}}))
	return must(workflow.Compile[struct{}, string](build, workflow.Config{Name: "contract.race", Description: "Drain the losing branch before returning.", Stages: []workflow.Stage{race}}))
}

// contractParent compiles a program that runs the delegate in its first turn
// and ends in its second, with the input that starts it.
type contractParent func(build run.Build, delegate run.ChildBinding, turns *atomic.Int32) (run.Program[run.Payload, run.Payload], run.Payload)

func interactionParent(build run.Build, delegate run.ChildBinding, turns *atomic.Int32) (run.Program[run.Payload, run.Payload], run.Payload) {
	binding := must(interaction.NewDelegate(interaction.DelegateConfig{Name: "delegate", Description: "Run the composite delegate.", Child: delegate}))
	program := contractInteraction(build, interaction.Config{
		Name:          "contract.parent",
		Description:   "Continue only after delegate quiescence.",
		MaxModelCalls: run.NewQuota(2),
		Tools:         must(interaction.NewToolSet(interaction.ToolSetConfig{Entries: []interaction.ToolEntry{{Delegate: binding}}})),
	}, chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		if turns.Add(1) == 1 {
			return contractToolCall("delegate", `{}`), nil
		}
		return contractText("drained"), nil
	}))
	return program.Erase(), must(run.EncodePayload(interaction.Input{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("run delegate"))}}))
}

func planningParent(build run.Build, delegate run.ChildBinding, turns *atomic.Int32) (run.Program[run.Payload, run.Payload], run.Payload) {
	done := must(planning.NewCondition("world.done", planning.TruthTrue))
	action := must(planning.NewAction(planning.ActionConfig{Name: "action.delegate", Description: "Run the composite delegate.", Effects: []planning.Condition{done}}))
	sensor := must(operation.Compile(build, operation.Config[struct{}, planning.WorldState]{
		Name: "contract.sensor", Description: "Report completion after the first observation.", Safety: operation.ReadOnly,
		Perform: func(context.Context, operation.Request[struct{}]) (planning.WorldState, error) {
			if turns.Add(1) > 1 {
				return planning.NewWorldState(done)
			}
			return planning.NewWorldState()
		},
	}))
	program := must(planning.Compile[struct{}](build, planning.Config{
		Name:              "contract.parent",
		Description:       "Sense only after child quiescence.",
		Goal:              must(planning.NewGoal(planning.GoalConfig{Name: "goal.done", Description: "Complete the task.", Conditions: []planning.Condition{done}})),
		Actions:           []planning.ActionBinding{{Action: action, Child: delegate}},
		Planner:           goap.New(goap.Config{}),
		MaxActionAttempts: run.NewQuota(2),
		Revision:          "sense-after-child",
		Sensor:            run.ChildBinding{Program: sensor.Erase()},
	}))
	return program.Erase(), must(run.EncodePayload(struct{}{}))
}

func answerContractGate(ctx context.Context, t *testing.T, runtime *run.Runtime, root run.ProcessID, gate run.ProgramRef) {
	t.Helper()
	for _, process := range must(runtime.Inspect(ctx, root)).Processes {
		if process.Program != gate {
			continue
		}
		if len(process.Waits) != 1 {
			t.Fatal("the input gate asks nothing")
		}
		if err := runtime.Process(process.ID).Answer(ctx, process.Waits[0].Key.ID(process.ID), "done"); err != nil {
			t.Fatal(err)
		}
	}
}

// checkContractDrain checks that the unknown outcome stays unknown, and that
// every process ends before its parent goes on.
func checkContractDrain(t *testing.T, log run.Log, unknown run.EffectID, delegate run.ProgramRef) {
	t.Helper()
	exits := make(map[run.ProcessID]run.LSN)
	var unknownAt, parentContinuedAt run.LSN
	var delegateID run.ProcessID
	for _, entry := range log.Entries {
		switch record := entry.Record.(type) {
		case run.Spawned:
			if record.Program == delegate {
				delegateID = record.Process
			}
		case run.EffectSettled:
			if record.ID == unknown {
				if record.Outcome.Status() != run.SettlementStatusUnknown {
					t.Fatal("cancellation invented a definite descendant outcome")
				}
				unknownAt = entry.LSN
			}
		case run.Stepped:
			if record.Process == log.Root && record.Transition.EffectCount() != 0 {
				parentContinuedAt = entry.LSN
			}
		case run.Exited:
			exits[record.Process] = entry.LSN
		}
	}
	lost, _ := unknown.Process.Parent()
	if unknownAt == 0 || exits[unknown.Process] <= unknownAt || exits[unknown.Process] >= exits[lost] || exits[lost] >= exits[delegateID] || exits[delegateID] >= parentContinuedAt || parentContinuedAt >= exits[log.Root] {
		t.Fatalf("unknown=%d parent continued=%d exit order did not drain child subtrees: %v", unknownAt, parentContinuedAt, exits)
	}
}
