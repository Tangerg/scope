// Package mariadb opens a [sqlstore.Store] over a MariaDB table.
//
// The table is a [sqlstore.MySQLTable] of the engine InnoDB. Its content and
// metadata are utf8mb4 columns of a TEXT type, of which JSON is one, and the
// metadata is NOT NULL. A query uses no vector index and ranks every row. A
// vector needs a finite squared norm in float32, and a positive one for cosine.
package mariadb
