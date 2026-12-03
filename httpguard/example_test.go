package httpguard_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/Tangerg/scope/httpguard"
)

func Example() {
	ctx := context.Background()
	host := &http.Client{}
	client, err := httpguard.New(ctx, httpguard.Config{
		HTTPClient: host,
		BaseURL:    "https://api.example/v1",
	})
	if err != nil {
		panic(err)
	}
	redirect, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.example:9443/result", nil)
	if err != nil {
		panic(err)
	}
	err = client.CheckRedirect(redirect, nil)
	fmt.Println("independent client:", client != host)
	fmt.Println("host transport unchanged:", host.Transport == nil)
	fmt.Println("other port rejected:", errors.Is(err, httpguard.ErrOriginNotAllowed))
	// Output:
	// independent client: true
	// host transport unchanged: true
	// other port rejected: true
}
