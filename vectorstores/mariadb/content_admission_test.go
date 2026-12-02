package mariadb

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
)

func TestContentAdmissionUsesNativeByteCapacity(t *testing.T) {
	for _, test := range []struct {
		name     string
		dataType string
		capacity int64
		text     string
		accepted bool
	}{
		{"TEXT exact bytes", "text", 65535, strings.Repeat("x", 65535), true},
		{"TEXT one byte over", "text", 65535, strings.Repeat("x", 65536), false},
		{"UTF-8 exact bytes", "text", 65535, strings.Repeat("界", 21845), true},
		{"UTF-8 one byte over", "text", 65535, strings.Repeat("界", 21845) + "x", false},
		{"host TINYTEXT", "tinytext", 255, strings.Repeat("x", 256), false},
		{"host MEDIUMTEXT", "mediumtext", 16777215, strings.Repeat("x", 65536), true},
	} {
		t.Run(test.name, func(t *testing.T) {
			statement := &writeStmt{}
			db := sql.OpenDB(resultConnector{stmt: statement, binding: []driver.Value{fixtureSpace.StorageKey(), "vector(2)", test.dataType, "utf8mb4", test.capacity, "longtext", "utf8mb4", int64(4294967295)}})
			t.Cleanup(func() {
				if err := db.Close(); err != nil {
					t.Error(err)
				}
			})
			store := catalogStore(t, db)
			docs := []*document.Document{{ID: "first", Text: "valid"}, {ID: "last", Text: test.text}}
			admissionErr := store.CheckDocuments(t.Context(), fixtureSpace, docs)
			writeErr := store.Upsert(t.Context(), fixtureBatch(docs))
			if test.accepted {
				if admissionErr != nil || writeErr != nil || len(statement.ids) != len(docs) {
					t.Fatalf("admission=%v upsert=%v writes=%v", admissionErr, writeErr, statement.ids)
				}
			} else if !errors.Is(admissionErr, vectorstore.ErrInvalidDocument) || !errors.Is(writeErr, vectorstore.ErrInvalidDocument) || len(statement.ids) != 0 {
				t.Fatalf("admission=%v upsert=%v writes=%v", admissionErr, writeErr, statement.ids)
			}
		})
	}
}

func TestContentBindingRejectsUnboundedOrLossySchemas(t *testing.T) {
	for _, test := range []struct {
		name     string
		dataType string
		charset  string
		capacity driver.Value
	}{
		{"character bound is not byte bound", "varchar", "utf8mb4", int64(65535)},
		{"non-Unicode text", "text", "latin1", int64(65535)},
		{"missing capacity", "text", "utf8mb4", nil},
		{"zero capacity", "text", "utf8mb4", int64(0)},
	} {
		t.Run(test.name, func(t *testing.T) {
			statement := &writeStmt{}
			db := sql.OpenDB(resultConnector{stmt: statement, binding: []driver.Value{fixtureSpace.StorageKey(), "vector(2)", test.dataType, test.charset, test.capacity, "longtext", "utf8mb4", int64(4294967295)}})
			t.Cleanup(func() {
				if err := db.Close(); err != nil {
					t.Error(err)
				}
			})
			if _, err := offlineStore(t, db).readBinding(t.Context()); err == nil {
				t.Fatal("incompatible native content column was bound")
			}
		})
	}
}
