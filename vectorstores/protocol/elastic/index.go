package elastic

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/httpguard"
)

const (
	mappingEndpoint  = "_mapping"
	settingsEndpoint = "_settings"
	searchEndpoint   = "_search"

	maximumDocumentIDBytes = 512
)

type indexName string

func (i indexName) validate() error {
	name := string(i)
	if name == "" || strings.TrimSpace(name) != name || strings.ContainsAny(name, ",/*?\\") {
		return errors.New("elastic: IndexName must name one concrete index")
	}
	return nil
}

// path addresses endpoint on this index alone.
func (i indexName) path(endpoint string) string {
	return "/" + httpguard.PathSegment(string(i)) + "/" + endpoint
}

func requireNativeID(id string) error {
	if len(id) > maximumDocumentIDBytes {
		return fmt.Errorf("%w: document ID exceeds native %d-byte limit", vectorstore.ErrInvalidDocument, maximumDocumentIDBytes)
	}
	return nil
}
