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

func awaitContractRecord(t *testing.T, ctx context.Context, runtime *run.Runtime, root run.ProcessID, matches func(run.Record) bool) run.Entry {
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
	for _, strategy := range []string{"interaction", "planning"} {
		t.Run(strategy, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			store := run.NewMemoryStore()
			runtime := must(run.New(ctx, run.Config{Store: store, Build: contractBuild}))
			defer runtime.Close(context.WithoutCancel(ctx))
			build := runtime.Build()
			gate := must(coordination.CompileInputGate[string, string](build, coordination.InputGateConfig{Name: "contract.gate", Description: "Wait for explicit completion."}))
			var loserCalls atomic.Int32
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
			delegate := must(workflow.Compile[struct{}, string](build, workflow.Config{Name: "contract.race", Description: "Drain the losing branch before returning.", Stages: []workflow.Stage{race}}))
			delegateBudget := run.Budget{Steps: run.NewQuota(96), Effects: run.NewQuota(80), Messages: run.NewQuota(96)}
			var rootCalls atomic.Int32
			var program run.Program[run.Payload, run.Payload]
			var input run.Payload
			if strategy == "interaction" {
				binding := must(interaction.NewDelegate(interaction.DelegateConfig{Name: "delegate", Description: "Run the composite delegate.", Child: run.ChildBinding{Program: delegate.Erase(), Budget: delegateBudget}}))
				program = contractInteraction(build, interaction.Config{Name: "contract.parent", Description: "Continue only after delegate quiescence.", MaxModelCalls: run.NewQuota(2), Tools: must(interaction.NewToolSet(interaction.ToolSetConfig{Entries: []interaction.ToolEntry{{Delegate: binding}}}))}, chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
					if rootCalls.Add(1) == 1 {
						return contractToolCall("delegate", `{}`), nil
					}
					return contractText("drained"), nil
				})).Erase()
				input = must(run.EncodePayload(interaction.Input{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("run delegate"))}}))
			} else {
				done := must(planning.NewCondition("world.done", planning.TruthTrue))
				action := must(planning.NewAction(planning.ActionConfig{Name: "action.delegate", Description: "Run the composite delegate.", Effects: []planning.Condition{done}}))
				sensor := must(operation.Compile(build, operation.Config[struct{}, planning.WorldState]{
					Name: "contract.sensor", Description: "Report completion after the first observation.", Safety: operation.ReadOnly,
					Perform: func(context.Context, operation.Request[struct{}]) (planning.WorldState, error) {
						if rootCalls.Add(1) > 1 {
							return planning.NewWorldState(done)
						}
						return planning.NewWorldState()
					},
				}))
				binding := planning.ActionBinding{Action: action, Child: run.ChildBinding{Program: delegate.Erase(), Budget: delegateBudget}}
				program = must(planning.Compile[struct{}](build, planning.Config{Name: "contract.parent", Description: "Sense only after child quiescence.", Goal: must(planning.NewGoal(planning.GoalConfig{Name: "goal.done", Description: "Complete the task.", Conditions: []planning.Condition{done}})), Actions: []planning.ActionBinding{binding}, Planner: goap.New(goap.Config{}), MaxActionAttempts: run.NewQuota(2), Revision: "sense-after-child", Sensor: run.ChildBinding{Program: sensor.Erase()}})).Erase()
				input = must(run.EncodePayload(struct{}{}))
			}
			handle := must(runtime.Start(ctx, program, run.StartRequest[run.Payload]{ID: run.StartID{Scope: "test", Key: rand.Text()}, Input: input}))
			unknown := awaitContractRecord(t, ctx, runtime, handle.ID(), func(record run.Record) bool {
				settled, ok := record.(run.EffectSettled)
				return ok && settled.Outcome.Status() == run.SettlementStatusUnknown
			}).Record.(run.EffectSettled)
			awaitContractRecord(t, ctx, runtime, handle.ID(), func(record run.Record) bool {
				step, ok := record.(run.Stepped)
				return ok && len(step.Transition.Waits()) > 0
			})
			view := must(runtime.Inspect(ctx, handle.ID()))
			for _, process := range view.Processes {
				if process.Program == gate.Ref() {
					owner, ok := runtime.Process(process.ID)
					if !ok || len(process.Waits) != 1 {
						t.Fatal("input gate owner missing")
					}
					if err := owner.Answer(ctx, process.Waits[0].Key, "done"); err != nil {
						t.Fatal(err)
					}
				}
			}
			lost, _ := unknown.ID.Process.Parent()
			awaitContractRecord(t, ctx, runtime, handle.ID(), func(record run.Record) bool {
				control, ok := record.(run.ChildCanceled)
				return ok && control.Process == lost
			})
			result := must(handle.Await(ctx))
			if result.Termination().Status() != run.StatusCompleted || rootCalls.Load() != 2 || loserCalls.Load() != 1 {
				t.Fatalf("drained result=%v root=%d loser=%d", result.Termination(), rootCalls.Load(), loserCalls.Load())
			}
			log, found, err := store.Load(ctx, handle.ID())
			if err != nil || !found {
				t.Fatal(found, err)
			}
			exits := make(map[run.ProcessID]run.LSN)
			var unknownAt, parentContinuedAt run.LSN
			var delegateID run.ProcessID
			for _, entry := range log.Entries {
				switch record := entry.Record.(type) {
				case run.Spawned:
					if record.Program == delegate.Ref() {
						delegateID = record.Process
					}
				case run.EffectSettled:
					if record.ID == unknown.ID {
						if record.Outcome.Status() != run.SettlementStatusUnknown {
							t.Fatal("cancellation invented a definite descendant outcome")
						}
						unknownAt = entry.LSN
					}
				case run.Stepped:
					if record.Process == handle.ID() && record.Transition.EffectCount() != 0 {
						parentContinuedAt = entry.LSN
					}
				case run.Exited:
					exits[record.Process] = entry.LSN
				}
			}
			if unknownAt == 0 || exits[unknown.ID.Process] <= unknownAt || exits[unknown.ID.Process] >= exits[lost] || exits[lost] >= exits[delegateID] || exits[delegateID] >= parentContinuedAt || parentContinuedAt >= exits[handle.ID()] {
				t.Fatalf("unknown=%d parent continued=%d exit order did not drain child subtrees: %v", unknownAt, parentContinuedAt, exits)
			}
		})
	}
}
