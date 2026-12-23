package sqlstore

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"
)

// Dialect is the SQL of one table.
type Dialect struct {
	// Names are already quoted.
	Names Names

	// Source is the table expression of a read, with any alias or index hint.
	// Hint follows SELECT.
	Source string
	Hint   string
	// Distance is the expression that measures a row against the query vector,
	// the first parameter of the statement. Smaller is nearer.
	Distance string
	// Upsert takes the ID, content, metadata, and encoded vector in that order.
	Upsert string

	// ParameterPrefix precedes the number of a parameter, counted from one. If
	// it is empty, every parameter is a question mark.
	ParameterPrefix string
	// Limit is the row-limiting clause, with %s in place of its parameter.
	Limit string

	// Ranking is the isolation of a filtered query, and Deletion that of a
	// filtered delete.
	Ranking  Isolation
	Deletion Isolation
	// ConditionalDelete deletes a match only if its metadata is unchanged, for
	// a database whose Deletion isolation allows concurrent writes.
	ConditionalDelete bool
}

// Isolation gives a transaction one snapshot of the table. Statements run first
// in it, for what Options cannot express.
type Isolation struct {
	Options    *sql.TxOptions
	Statements []string
}

func (d Dialect) parameter(position int) string {
	if d.ParameterPrefix == "" {
		return "?"
	}
	return d.ParameterPrefix + strconv.Itoa(position)
}

func (d Dialect) limit(position int) string {
	return fmt.Sprintf(d.Limit, d.parameter(position))
}

func (d Dialect) selected(first, count int) string {
	var where strings.Builder
	where.WriteString(" WHERE " + d.Names.ID + " IN (")
	for index := range count {
		if index > 0 {
			where.WriteString(", ")
		}
		where.WriteString(d.parameter(first + index))
	}
	where.WriteString(")")
	return where.String()
}

func (d Dialect) read(columns string) string {
	statement := "SELECT "
	if d.Hint != "" {
		statement += d.Hint + " "
	}
	return statement + columns + " FROM " + d.Source
}

func (d Dialect) rank(ids int) string {
	statement := d.read(d.Names.ID + ", " + d.Names.Content + ", " + d.Names.Metadata + ", " + d.Distance + " AS distance")
	if ids > 0 {
		statement += d.selected(2, ids)
	}
	return statement + " ORDER BY distance ASC, " + d.Names.ID + " ASC " + d.limit(ids+2)
}

func (d Dialect) page(resumed bool) string {
	statement, position := d.read(d.Names.ID+", "+d.Names.Metadata), 1
	if resumed {
		statement += " WHERE " + d.Names.ID + " > " + d.parameter(position)
		position++
	}
	return statement + " ORDER BY " + d.Names.ID + " ASC " + d.limit(position)
}

func (d Dialect) delete(ids int) string {
	return "DELETE FROM " + d.Names.QualifiedTable() + d.selected(1, ids)
}

func (d Dialect) deleteUnchanged(matches int) string {
	conditions := make([]string, matches)
	for index := range conditions {
		conditions[index] = "(" + d.Names.ID + " = " + d.parameter(2*index+1) + " AND " + d.Names.Metadata + " = " + d.parameter(2*index+2) + ")"
	}
	return "DELETE FROM " + d.Names.QualifiedTable() + " WHERE " + strings.Join(conditions, " OR ")
}
