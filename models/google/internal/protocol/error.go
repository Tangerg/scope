package protocol

import (
	"fmt"
	"net/http"

	"github.com/Tangerg/scope/httpguard"
)

func newResponseError(cause error, status int, header http.Header) error {
	return fmt.Errorf("%w: %w", httpguard.NewResponseError(status, header), cause)
}
