// Package clickhouse implements a vector store over a ClickHouse table.
//
// The server must support transactions, which are experimental in ClickHouse
// and need Keeper. The table is a ReplacingMergeTree without a version argument
// or a partition key, and is ordered by the ID. The ID, the content, and the
// metadata are String and the embedding is Array(Float32), all without a
// default. Two constraints are required, vec_len CHECK length(embedding) = N,
// which declares the width, and vec_finite CHECK arrayAll(x -> isFinite(x),
// embedding).
//
// Upsert writes a batch with one statement. If the answer is lost, every ID of
// the batch is unconfirmed. Query takes no metadata filter and ranks every row.
// Scan and DeleteMatching read the table in one transaction, which does not
// isolate them from a writer that uses none, and count the bytes of the ID and
// the metadata of each row. Scan also counts the content. DeleteMatching
// deletes every match or none.
package clickhouse
