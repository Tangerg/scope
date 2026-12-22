package sqlstore

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"
)

// Dialect is the SQL of one admitted table.
type Dialect struct {
	// Names are already quoted.
	Names Names

	// Source is the table as reads name it, with the alias and index hint that
	// keep them on its primary rows. Hint follows SELECT.
	Source string
	Hint   string
	// Distance measures a row against the encoded query vector, which is every
	// ranking statement's first parameter. Smaller is nearer.
	Distance string
	// Upsert takes the ID, content, metadata, and encoded vector in that order.
	Upsert string

	// ParameterPrefix numbers parameters from one behind it; without one every
	// parameter is a question mark.
	ParameterPrefix string
	// Limit is the row-limiting clause, with %s in place of its parameter.
	Limit string

	// Ranking holds one snapshot for a filtered query, Deletion for a filtered
	// delete.
	Ranking  Isolation
	Deletion Isolation
	// ConditionalDelete repeats the metadata a match was selected by in its
	// delete, for a database whose Deletion isolation admits concurrent writers.
	ConditionalDelete bool
}

// Isolation is how a database is asked for one snapshot: the options its
// driver understands, then the statements for what the driver cannot express.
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

// selected restricts a statement to count IDs whose parameters start at first.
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

// rank orders the whole table, or only the given number of IDs, by distance.
func (d Dialect) rank(ids int) string {
	statement := d.read(d.Names.ID + ", " + d.Names.Content + ", " + d.Names.Metadata + ", " + d.Distance + " AS distance")
	if ids > 0 {
		statement += d.selected(2, ids)
	}
	return statement + " ORDER BY distance ASC, " + d.Names.ID + " ASC " + d.limit(ids+2)
}

// page reads metadata in binary ID order, from the start or after one ID.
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
