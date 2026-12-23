package sqlstore

import (
	"fmt"
	"regexp"
	"strings"
)

var identifierPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Names are the identifiers of a table. An empty Schema selects the current one
// of the connection.
type Names struct {
	Schema    string
	Table     string
	ID        string
	Content   string
	Metadata  string
	Embedding string
}

// Validate requires plain identifiers and distinct column names. The supported
// databases ignore the case of a column name, even of a quoted one.
func (n Names) Validate() error {
	if n.Schema != "" {
		if err := validateIdentifier("SchemaName", n.Schema); err != nil {
			return err
		}
	}
	if err := validateIdentifier("TableName", n.Table); err != nil {
		return err
	}
	columns := [...]struct{ role, name string }{
		{"IDColumn", n.ID}, {"ContentColumn", n.Content},
		{"MetadataColumn", n.Metadata}, {"EmbeddingColumn", n.Embedding},
	}
	owners := make(map[string]string, len(columns))
	for _, column := range columns {
		if err := validateIdentifier(column.role, column.name); err != nil {
			return err
		}
		identity := strings.ToLower(column.name)
		if owner, exists := owners[identity]; exists {
			return fmt.Errorf("%s and %s must name distinct columns", owner, column.role)
		}
		owners[identity] = column.role
	}
	return nil
}

// Map applies rewrite to every name that is not empty.
func (n Names) Map(rewrite func(string) string) Names {
	if n.Schema != "" {
		n.Schema = rewrite(n.Schema)
	}
	n.Table = rewrite(n.Table)
	n.ID, n.Content = rewrite(n.ID), rewrite(n.Content)
	n.Metadata, n.Embedding = rewrite(n.Metadata), rewrite(n.Embedding)
	return n
}

// QualifiedTable returns the name of the table, after that of the schema if
// there is one.
func (n Names) QualifiedTable() string {
	if n.Schema == "" {
		return n.Table
	}
	return n.Schema + "." + n.Table
}

func validateIdentifier(role, name string) error {
	if !identifierPattern.MatchString(name) {
		return fmt.Errorf("%s=%q must match %s", role, name, identifierPattern)
	}
	return nil
}
