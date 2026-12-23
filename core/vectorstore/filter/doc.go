// Package filter defines the metadata filters of vector stores.
//
// Build a [Predicate] with functions such as [EQ], [In], and [And], or parse
// the textual form with [Parse].
//
// A backend either gives a predicate the meaning it has under [Match] or
// rejects it. A compiler for a native filter language validates the predicate
// and walks its nodes. A store without native filters evaluates Match itself.
package filter
