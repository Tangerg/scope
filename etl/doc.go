// Package etl provides explicit extract-transform-load building blocks for
// documents.
//
// Format readers extract source data into core document values. Formatters,
// splitting, and identifier assignment transform those values for a downstream
// index; rag/index.Writer groups the exact embedded texts under its own budget.
// A [Splitter] applies one [TextSplitter] policy to documents and owns chunk
// metadata and lineage for every policy.
//
// Named readers bind the source and revision to the original bytes in
// document.Provenance. Splitting appends a chunk to its parent's path, leaving
// business metadata untouched. Byte positions are present only where a reader
// can prove an exact half-open interval in the original input.
//
// Formats whose parser dependencies are materially larger are separate leaf
// modules.
package etl
