//go:build integration

package neo4j_test

import (
	"context"
	"crypto/rand"
	"os"
	"strings"
	"testing"
	"time"

	sdkneo4j "github.com/neo4j/neo4j-go-driver/v6/neo4j"

	"github.com/Tangerg/scope/session/storetest"
	"github.com/Tangerg/scope/sessionstores/neo4j"
)

func TestNativeAppendAndClosure(t *testing.T) {
	uri := os.Getenv("SCOPE_SESSION_NEO4J_URI")
	if uri == "" {
		t.Skip("SCOPE_SESSION_NEO4J_URI is required")
	}
	driver, err := sdkneo4j.NewDriver(uri, sdkneo4j.BasicAuth(os.Getenv("SCOPE_SESSION_NEO4J_USER"), os.Getenv("SCOPE_SESSION_NEO4J_PASSWORD"), ""))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := driver.Close(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	label := "History_" + strings.ToLower(rand.Text())
	conversationLabel := label + "Conversation"
	store, err := neo4j.NewStore(t.Context(), neo4j.StoreConfig{Driver: driver, AppendLabel: label, ConversationLabel: conversationLabel, InitializeSchema: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 30*time.Second)
		defer cancel()
		for _, query := range []string{"MATCH (n:" + label + ") DELETE n", "MATCH (n:" + conversationLabel + ") DELETE n", "DROP CONSTRAINT " + label + "_id_unique IF EXISTS", "DROP CONSTRAINT " + conversationLabel + "_id_unique IF EXISTS", "DROP INDEX " + label + "_order IF EXISTS"} {
			if _, err := sdkneo4j.ExecuteQuery(ctx, driver, query, nil, sdkneo4j.EagerResultTransformer, sdkneo4j.ExecuteQueryWithDatabase(neo4j.DefaultDatabase)); err != nil {
				t.Error(err)
			}
		}
	})
	storetest.RunAtomic(t, store)
}
