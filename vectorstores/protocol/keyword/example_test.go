package keyword_test

import (
	"fmt"
	"slices"

	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/vectorstores/protocol/keyword"
)

func Example() {
	fields, err := metadata.FromValues(map[string]any{"city": "Paris", "tags": []string{"Paris"}, "empty": nil})
	if err != nil {
		panic(err)
	}
	terms, err := keyword.Project(fields)
	if err != nil {
		panic(err)
	}
	fmt.Println(slices.Contains(terms, keyword.String("city", "Paris")))
	fmt.Println(slices.Contains(terms, keyword.String("tags", "Paris")))
	fmt.Println(slices.Contains(terms, keyword.Presence("empty")))
	// Output:
	// true
	// false
	// false
}
