package decision_test

import (
	"context"
	"encoding/json/jsontext"
	"fmt"

	"github.com/Tangerg/scope/core/decision"
)

func Example() {
	model := decision.ModelFunc(func(_ context.Context, request *decision.Request) (*decision.Response, error) {
		result := &decision.Response{Answers: []decision.Answer{{Name: "billing", Predicate: new(decision.Probability(0.92))}}}
		if err := result.ValidateFor(request); err != nil {
			return nil, err
		}
		return result, nil
	})
	response, err := model.Call(context.Background(), &decision.Request{
		Input: jsontext.Value(`{"ticket":"I was charged twice"}`),
		Questions: []decision.Question{{
			Name: "billing", Instructions: "Does the ticket concern billing?", Predicate: &decision.PredicateQuestion{},
		}},
	})
	if err != nil {
		panic(err)
	}
	if *response.Answers[0].Predicate >= 0.8 {
		fmt.Println("route to billing")
	}
	// Output: route to billing
}
