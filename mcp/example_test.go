package mcp_test

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/mcp"
)

func ExampleDiscoverTools() {
	count := 0
	for remote, err := range mcp.DiscoverTools(context.Background(), nil, mcp.ToolDiscoveryConfig{}) {
		if err != nil {
			panic(err)
		}
		fmt.Println(remote.Identity())
		count++
	}
	fmt.Println(count)
	// Output:
	// 0
}
