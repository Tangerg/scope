// Package sqlstore is the one vector store over SQL databases that rank rows in
// a plain table. It owns admission, row write acknowledgments, ranking,
// budgeted scans, and deletion; an adapter supplies its native table: the
// schema it creates and admits, and that table's SQL dialect.
//
// Query ranks natively and supports no metadata filter. QueryByScan and
// DeleteMatching page through the table in ID order inside one transaction and
// charge each row's stored ID and metadata bytes as it is read, so a scan past
// its budget stops within the page that exhausted it and reports no result.
// DeleteMatching validates the whole selection before its first delete.
//
// A failed Upsert row reports the acknowledged rows before it, its own unknown
// status, and the unattempted rows after it.
package sqlstore
