package jsoncodec_test

import (
	"encoding/json"
	"fmt"

	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

func ExampleUnmarshal() {
	value, err := jsoncodec.Unmarshal[any]([]byte(`[9007199254740993,1.00e+2]`))
	if err != nil {
		panic(err)
	}
	for _, entry := range value.([]any) {
		fmt.Println(entry.(json.Number))
	}
	// Output:
	// 9007199254740993
	// 1.00e+2
}
