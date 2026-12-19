package inmemory_test

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/core/vectorstore/inmemory"
)

func Example() {
	store, err := inmemory.NewStore(context.Background(), inmemory.StoreConfig{Space: testSpace, Dimensions: 4})
	if err != nil {
		panic(err)
	}
	fmt.Println(store.Len())
	// Output: 0
}

func ExamplePair() {
	pair, err := inmemory.NewPair([]float64{1, 0}, []float64{0, 1})
	if err != nil {
		panic(err)
	}
	fmt.Println(pair.Cosine())
	fmt.Println(pair.At(0))
	// Output:
	// 0.5
	// 1 0
}
