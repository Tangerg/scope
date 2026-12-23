package catalog_test

import (
	"fmt"

	"github.com/Tangerg/scope/core/chat"

	"github.com/Tangerg/scope/models/catalog"
)

func ExamplePricingSchedule_Cost() {
	pricing := catalog.PricingSchedule{{
		InputPer1M: 1, OutputPer1M: 2, CacheReadPer1M: new(0.25),
	}}
	cost, err := pricing.Cost(chat.Usage{
		InputTokens: 1000, OutputTokens: 100, CacheReadInputTokens: new(int64(400)),
	})
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Printf("USD %.6f\n", cost)
	// Output: USD 0.000900
}

func ExampleLookupModel() {
	model, found := catalog.LookupModel("openai", "gpt-4o")
	if !found {
		fmt.Println("unknown model")
		return
	}
	fmt.Println(model.ID)
	// Output: gpt-4o
}
