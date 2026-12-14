// Package mariadb stores precomputed vectors in a Host-provisioned MariaDB table
// with a durable space marker and a fixed native VECTOR width.
//
// Configured schema, table, and column names are quoted native identifiers.
// Content and metadata require utf8mb4 TEXT-family columns (JSON is LONGTEXT),
// whose byte capacities are checked for the whole batch, including JSON
// expansion, before writes. Vectors need a finite float32 squared norm, and
// cosine a positive one.
//
// Query ranks natively and supports no metadata filter. QueryByScan and
// DeleteMatching read metadata once in one scan transaction, charging stored ID
// and metadata bytes, and DeleteMatching keeps its matched IDs until the whole
// selection is validated. A failed Upsert row reports the acknowledged rows
// before it, its own unknown status, and the unattempted rows after it.
package mariadb
