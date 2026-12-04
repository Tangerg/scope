// Package sqlstore writes precomputed vector records through database/sql.
// Each row is acknowledged independently. The adapter owns its SQL dialect,
// schema admission and native parameter encodings.
package sqlstore
