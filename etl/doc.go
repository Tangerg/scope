// Package etl turns source data into documents for an index.
//
// A reader of an [io.Reader] reads it once. Every further or concurrent Read
// returns [ErrSourceConsumed], and a retry needs a new reader of the reopened
// source. A Read that finds ctx already done does not count.
//
// A reader with a SourceName records the source and its revision in
// [document.Provenance], and byte positions only where it knows them exactly. A
// [Splitter] adds the position of each chunk.
package etl
