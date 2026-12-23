package tiktoken_test

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/tokenizers/tiktoken"
)

func ExampleNew() {
	tokenizer, err := tiktoken.New(context.Background(), tiktoken.O200KBase)
	if err != nil {
		panic(err)
	}
	count, err := tokenizer.CountText(context.Background(), "hello")
	if err != nil {
		panic(err)
	}
	fmt.Println(count)
	// Output: 1
}
