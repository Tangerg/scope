package mariadb

import (
	"testing"

	"github.com/Tangerg/scope/core/vectorstore/storetest"
	"github.com/Tangerg/scope/vectorstores/protocol/sqlstore"
)

func TestStoreConformance(t *testing.T) {
	storetest.Run(t, new(sqlstore.Store), storetest.Capabilities{
		Upserter: true, Querier: true, IDDeleter: true, FilterDeleter: false,
	})
}
