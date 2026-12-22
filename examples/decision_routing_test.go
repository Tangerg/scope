package examples_test

import (
	"context"
	jsonv2 "encoding/json/v2"
	"fmt"

	"github.com/Tangerg/scope/agent/operation"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/workflow"
	"github.com/Tangerg/scope/core/decision"
)

// assessment has no Billing probability when the model declined to answer.
type assessment struct {
	Billing *decision.Probability `json:"billing,omitzero"`
}

func Example_decisionRouting() {
	ctx := context.Background()
	runtime := contractValue(run.New(ctx, run.Config{Build: "ticket-routing", Store: run.NewMemoryStore()}))
	defer runtime.Close(ctx)
	compiler := runtime.Compiler()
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
	// A billable model keeps the default Safety, so recovery never asks it twice.
	assess := contractValue(operation.Compile(compiler, operation.Config[string, assessment]{
		Name: "ticket.assess", Description: "Assess whether a ticket concerns billing.",
		Perform: func(ctx context.Context, ticket operation.Request[string]) (assessment, error) {
			input, err := jsonv2.Marshal(ticket.Input)
			if err != nil {
				return assessment{}, err
			}
			request, err := decision.NewRequest(input, []decision.Question{{
				Name: "billing", Instructions: "Does the ticket concern billing?", Predicate: &decision.PredicateQuestion{},
			}})
			if err != nil {
				return assessment{}, err
			}
			response, err := model.Call(ctx, request)
			if err != nil {
				return assessment{}, err
			}
			if err = response.ValidateFor(request); err != nil {
				return assessment{}, err
			}
			return assessment{Billing: response.First().Predicate}, nil
		},
	}))
	call := contractValue(workflow.Call(workflow.CallConfig{ID: "assess", Child: run.ChildBinding{Program: assess.Erase()}}))
	var cases []workflow.SwitchCase
	for _, queue := range []string{"billing", "support", "review"} {
		stage := contractValue(workflow.Transform("assign", func(assessment) (string, error) { return queue, nil }))
		branch := contractValue(workflow.Compile[assessment, string](compiler, workflow.Config{
			Name: "ticket." + queue, Description: "Select the queue.", Revision: "assign-v1", Configuration: queue, Stages: []workflow.Stage{stage},
		}))
		cases = append(cases, workflow.SwitchCase{ID: queue, Child: run.ChildBinding{Program: branch.Erase()}})
	}
	route := contractValue(workflow.Switch(workflow.SwitchConfig[assessment]{
		ID: "route", Cases: cases, Select: func(result assessment) (string, error) {
			switch {
			case result.Billing == nil:
				return "review", nil
			case *result.Billing >= 0.8:
				return "billing", nil
			default:
				return "support", nil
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
