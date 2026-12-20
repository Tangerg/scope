package examples_test

import (
	"context"
	"encoding/json/jsontext"
	"fmt"

	"github.com/Tangerg/scope/agent/planning"
	"github.com/Tangerg/scope/agent/planning/goap"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/workflow"
	"github.com/Tangerg/scope/core/decision"
)

func Example_decisionRouting() {
	ctx := context.Background()
	runtime := contractValue(run.New(ctx, run.Config{Build: "ticket-routing", Store: run.NewMemoryStore()}))
	defer runtime.Close(ctx)
	compiler := runtime.Compiler()
	billing := contractValue(planning.NewCondition("ticket.billing", planning.TruthTrue))
	other := contractValue(planning.NewCondition("ticket.billing", planning.TruthFalse))

	// Sensing can replay. This model is local and deterministic. A billable
	// service belongs in a non-replayable Effect whose recorded answer is read here.
	model := decision.ModelFunc(func(_ context.Context, request decision.Request) (*decision.Response, error) {
		answer := decision.Answer{Name: "billing"}
		switch string(request.Input()) {
		case `"duplicate charge"`:
			answer.Predicate = new(decision.Probability(0.95))
		case `"change my address"`:
			answer.Predicate = new(decision.Probability(0.04))
		default:
			answer.Refusal = &decision.Refusal{Reason: "Insufficient information"}
		}
		return decision.NewResponse([]decision.Answer{answer}, nil)
	})
	assess := planning.SensorFunc(func(ctx context.Context, observation planning.SenseRequest) (planning.WorldState, error) {
		request, err := decision.NewRequest(jsontext.Value(observation.Input.JSON()), []decision.Question{{
			Name: "billing", Instructions: "Does the ticket concern billing?", Predicate: &decision.PredicateQuestion{},
		}})
		if err != nil {
			return planning.WorldState{}, err
		}
		response, err := model.Call(ctx, request)
		if err != nil {
			return planning.WorldState{}, err
		}
		if err = response.ValidateFor(request); err != nil {
			return planning.WorldState{}, err
		}
		answer := response.First()
		if answer.Refusal != nil {
			return planning.NewWorldState()
		}
		if *answer.Predicate >= 0.8 {
			return planning.NewWorldState(billing)
		}
		return planning.NewWorldState(other)
	})
	child := contractValue(planning.Compile[string](compiler, planning.Config{
		Name: "ticket.assess", Description: "Observe whether a ticket concerns billing.", Revision: "local-rubric-v1",
		Goal:    contractValue(planning.NewGoal(planning.GoalConfig{Name: "ticket.billing", Description: "Identify billing tickets.", Conditions: []planning.Condition{billing}})),
		Planner: goap.New(goap.Config{}), Sensor: assess,
	}))
	call := contractValue(workflow.Call(workflow.CallConfig{ID: "assess", Child: run.ChildBinding{Program: child.Erase()}}))
	var cases []workflow.SwitchCase
	for _, queue := range []string{"billing", "support", "review"} {
		stage := contractValue(workflow.Transform("assign", func(planning.Output) (string, error) { return queue, nil }))
		branch := contractValue(workflow.Compile[planning.Output, string](compiler, workflow.Config{
			Name: "ticket." + queue, Description: "Select the queue.", Revision: "assign-v1", Configuration: queue, Stages: []workflow.Stage{stage},
		}))
		cases = append(cases, workflow.SwitchCase{ID: queue, Child: run.ChildBinding{Program: branch.Erase()}})
	}
	route := contractValue(workflow.Switch(workflow.SwitchConfig[planning.Output]{
		ID: "route", Cases: cases, Select: func(result planning.Output) (string, error) {
			switch result.WorldState.Truth("ticket.billing") {
			case planning.TruthTrue:
				return "billing", nil
			case planning.TruthFalse:
				return "support", nil
			default:
				return "review", nil
			}
		},
	}))
	program := contractValue(workflow.Compile[string, string](compiler, workflow.Config{
		Name: "ticket.route", Description: "Route from the committed assessment.", Revision: "queues-v1", Stages: []workflow.Stage{call, route},
	}))
	for _, ticket := range []string{"duplicate charge", "change my address", "please help"} {
		fmt.Println(contractValue(runtime.Run(ctx, program, ticket)))
	}
	// Output:
	// billing
	// support
	// review
}
