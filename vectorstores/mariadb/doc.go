// Package mariadb opens a [sqlstore.Store] over a Host-provisioned MariaDB table
// with a durable space marker and a fixed native VECTOR width.
//
// Configured schema, table, and column names are quoted native identifiers.
// Content and metadata require utf8mb4 TEXT-family columns (JSON is LONGTEXT),
// whose byte capacities are checked for the whole batch, including JSON
// expansion, before writes. Metadata is NOT NULL: a document without metadata
// stores JSON null.
//
// Vectors need a finite float32 squared norm, and cosine a positive one.
package mariadb
