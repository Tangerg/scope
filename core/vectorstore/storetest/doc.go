// Package storetest provides conformance suites for vector stores and filters.
//
// [Run] checks the exact capability set and validation before external I/O.
// Undeclared and missing capabilities both fail; a no-op Close is not cleanup.
// Provider tests own exact wire assertions.
// [FilterConformance] runs isolated backend queries and compares selected IDs
// with exact expectations and [filter.Match]. Its callback must query the backend,
// not evaluate the predicate locally. Unsupported semantics need classified errors.
// [ProvenanceConformance] checks source fidelity and isolation from metadata filters.
package storetest
