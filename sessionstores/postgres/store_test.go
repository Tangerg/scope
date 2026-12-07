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

// Invalid configurations must fail before the pool is used.
func stubPool() *pgxpool.Pool { return new(pgxpool.Pool) }

func TestNewStoreRequiresPool(t *testing.T) {
	config := postgres.StoreConfig{}
	if err := config.Validate(); err == nil {
		t.Fatal("StoreConfig.Validate should reject a nil Pool")
	}
	_, err := postgres.NewStore(t.Context(), config)
	if err == nil {
		t.Fatal("expected error when Pool is nil")
	}
	if !strings.Contains(err.Error(), "pool") {
		t.Fatalf("err = %v; should mention pool", err)
	}
}

func TestNewStoreRejectsBadIdentifier(t *testing.T) {
	cases := []struct {
		name   string
		config postgres.StoreConfig
	}{
		{
			name:   "schema with semicolon",
			config: postgres.StoreConfig{Pool: stubPool(), SchemaName: "public; DROP TABLE x"},
		},
		{
			name:   "table with hyphen",
			config: postgres.StoreConfig{Pool: stubPool(), TableName: "chat history"},
		},
		{
			name:   "conversation table starting with digit",
			config: postgres.StoreConfig{Pool: stubPool(), ConversationTableName: "1bad"},
		},
		{
			name:   "table with space",
			config: postgres.StoreConfig{Pool: stubPool(), TableName: "chat history"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := postgres.NewStore(t.Context(), tc.config)
			if err == nil {
				t.Fatal("expected identifier-validation error")
			}
			if !strings.Contains(err.Error(), "valid unquoted identifier") {
				t.Fatalf("err = %v; should explain identifier requirement", err)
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
		t.Fatalf("expected success, got %v", err)
	}
}

func TestAppendDoesNotAcknowledgeWhenTransactionCannotBegin(t *testing.T) {
	pool := protocolPool(t, protocolStep{query: schemaQuery, replies: schemaDescription(pgtype.ByteaOID)})
	store, err := postgres.NewStore(t.Context(), postgres.StoreConfig{Pool: pool})
	if err != nil {
		t.Fatal(err)
	}

	pool.Close()
	receipt, err := store.Append(t.Context(), newBatch(t, chat.NewUserMessage(chat.NewTextPart("hello"))))
	if err == nil {
		t.Fatal("expected transaction admission error")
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
	pool := protocolPool(t, protocolStep{query: strings.NewReplacer("public", "TenantA", "chat_history", "History").Replace(schemaQuery), replies: schemaDescription(pgtype.ByteaOID)})
	if _, err := postgres.NewStore(ctx, postgres.StoreConfig{Pool: pool, SchemaName: "TenantA", TableName: "History"}); err != nil {
		t.Fatal(err)
	}
}
