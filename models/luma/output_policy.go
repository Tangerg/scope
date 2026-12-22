package luma

import (
	"errors"
	"fmt"

	"github.com/Tangerg/scope/httpguard"
)

// Provider-generated URLs are data, not a grant to use the host's network or
// cookies. Only the host can authorize output origins for this binding.
func outputOrigins(configured []string) (httpguard.Origins, error) {
	if len(configured) == 0 {
		return nil, errors.New("luma: OutputOrigins must authorize at least one output origin")
	}
	origins, err := httpguard.ParseOrigins(configured)
	if err != nil {
		return nil, fmt.Errorf("luma: OutputOrigins: %w", err)
	}
	return origins, nil
}
