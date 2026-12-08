package decision_test

import (
	"context"
	"encoding/json/jsontext"
	"fmt"

	"github.com/Tangerg/scope/core/decision"
)

func Example() {
	model := decision.ModelFunc(func(_ context.Context, request *decision.Request) (*decision.Response, error) {
		result, err := decision.NewResponse([]decision.Answer{{Name: "billing", Predicate: new(decision.Probability(0.92))}}, nil)
		if err != nil {
			return nil, err
		}
		if err := result.ValidateFor(request); err != nil {
			return nil, err
		}
		return result, nil
	})
	request, err := decision.NewRequest(
		jsontext.Value(`{"ticket":"I was charged twice"}`),
		[]decision.Question{{
			Name: "billing", Instructions: "Does the ticket concern billing?", Predicate: &decision.PredicateQuestion{},
		}},
	)
	if err != nil {
		panic(err)
	}
	response, err := model.Call(context.Background(), request)
	if err != nil {
		panic(err)
	}
	if *response.First().Predicate >= 0.8 {
		fmt.Println("route to billing")
	}
	// Output: route to billing
}
