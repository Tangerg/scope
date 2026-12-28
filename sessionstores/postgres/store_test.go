package postgres_test

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/session"
	"github.com/Tangerg/scope/sessionstores/postgres"
)

func stubPool() *pgxpool.Pool { return new(pgxpool.Pool) }

func TestNewStoreRequiresPool(t *testing.T) {
	config := postgres.StoreConfig{}
	if err := config.Validate(); err == nil {
		t.Error("StoreConfig.Validate() accepted a nil Pool")
	}
	if _, err := postgres.NewStore(t.Context(), config); err == nil {
		t.Error("NewStore() accepted a nil Pool")
	}
}

func TestNewStoreRejectsBadIdentifier(t *testing.T) {
	for _, test := range []struct {
		name       string
		identifier string
		config     postgres.StoreConfig
	}{
		{name: "schema with semicolon", identifier: "public; DROP TABLE x", config: postgres.StoreConfig{SchemaName: "public; DROP TABLE x"}},
		{name: "table with hyphen", identifier: "chat-history", config: postgres.StoreConfig{TableName: "chat-history"}},
		{name: "conversation table starting with digit", identifier: "1bad", config: postgres.StoreConfig{ConversationTableName: "1bad"}},
		{name: "table with space", identifier: "chat history", config: postgres.StoreConfig{TableName: "chat history"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.config.Pool = stubPool()
			if _, err := postgres.NewStore(t.Context(), test.config); err == nil || !strings.Contains(err.Error(), test.identifier) {
				t.Fatalf("NewStore(%+v) error = %v, want one that names %q", test.config, err, test.identifier)
			}
		})
	}
}

func TestConfigAcceptsValidIdentifiers(t *testing.T) {
	err := (postgres.StoreConfig{
		Pool:                  stubPool(),
		SchemaName:            "my_schema",
		TableName:             "chat_history",
		ConversationTableName: "custom_conversations",
	}).Validate()
	if err != nil {
		t.Fatalf("StoreConfig.Validate() = %v, want nil", err)
	}
}

func TestAppendDoesNotAcknowledgeWhenTransactionCannotBegin(t *testing.T) {
	pool := protocolPool(t, protocolStep{query: schemaQuery, replies: schemaDescription(pgtype.TextOID)})
	store, err := postgres.NewStore(t.Context(), postgres.StoreConfig{Pool: pool})
	if err != nil {
		t.Fatal(err)
	}

	pool.Close()
	receipt, err := store.Append(t.Context(), newBatch(t, chat.NewUserMessage(chat.NewTextPart("hello"))))
	if err == nil {
		t.Fatal("Append() succeeded on a closed pool")
	}
	if receipt != (session.Receipt{}) {
		t.Fatalf("receipt = %+v before transaction admission", receipt)
	}
}

func TestNamesMustNotAliasPostgresTruncationOrCaseFolding(t *testing.T) {
	cfg := postgres.StoreConfig{Pool: stubPool(), TableName: strings.Repeat("a", 64)}
	if err := cfg.Validate(); err == nil {
		t.Fatal("64-byte table name could alias another table")
	}
	cfg.TableName = strings.Repeat("b", 57)
	cfg.ConversationTableName = "conversations"
	if err := cfg.Validate(); err != nil {
		t.Fatal("turn table name fits", err)
	}
	cfg.InitializeSchema = true
	if err := cfg.Validate(); err == nil {
		t.Fatal("derived active turn index silently truncated")
	}
	ctx := t.Context()
	pool := protocolPool(t, protocolStep{query: strings.NewReplacer("public", "TenantA", "chat_history", "History").Replace(schemaQuery), replies: schemaDescription(pgtype.TextOID)})
	if _, err := postgres.NewStore(ctx, postgres.StoreConfig{Pool: pool, SchemaName: "TenantA", TableName: "History"}); err != nil {
		t.Fatal(err)
	}
}
