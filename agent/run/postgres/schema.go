package postgres

import (
	_ "embed"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/Tangerg/scope/agent/run"
)

const maxIdentifierBytes = 63

const (
	schemaMarker     = "$schema"
	checkpointMarker = "$checkpoint"
)

//go:embed schema.sql
var schemaTemplate string

func namespace(name string) (string, error) {
	if name == "" || len(name) > maxIdentifierBytes || !utf8.ValidString(name) || strings.ContainsRune(name, 0) {
		return "", fmt.Errorf("%w: invalid schema name", ErrInvalidConfig)
	}
	return pgx.Identifier{name}.Sanitize(), nil
}

func logRelation(schema string) string { return schema + ".log" }

// SchemaSQL returns the statements that create the tables of a [Store] in the
// schema name, which must exist. They fail if there is already a table of that
// name.
func SchemaSQL(name string) (string, error) {
	schema, err := namespace(name)
	if err != nil {
		return "", err
	}
	return strings.NewReplacer(schemaMarker, schema, checkpointMarker, checkpointKind).Replace(schemaTemplate), nil
}

// A bound parameter would let a generic plan miss the partial index predicate
// and scan the whole log.
const checkpointKind = "'" + string(run.RecordKindCheckpoint) + "'"
