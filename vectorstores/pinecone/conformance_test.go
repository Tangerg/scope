package pinecone

import (
	"testing"

	"github.com/Tangerg/scope/core/vectorstore/storetest"
)

func TestStoreConformance(t *testing.T) {
	storetest.Run(t, new(Store), storetest.Capabilities{
		Upserter: true, Querier: true, IDDeleter: true, FilterDeleter: true, Closer: true,
	})
}
