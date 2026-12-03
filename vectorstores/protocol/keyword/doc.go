// Package keyword derives exact, indexable string terms from canonical document
// metadata for native indexes that support keyword membership. It never coerces
// a list to a scalar or a number to a float.
//
// The terms are persisted by every store that indexes them, so this module is
// the one owner of their spelling: the stores that write terms and the
// predicates that query them share it instead of each deriving its own.
package keyword
