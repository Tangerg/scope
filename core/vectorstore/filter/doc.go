// Package filter defines the stable metadata-filter expression vocabulary used
// by vector stores.
//
// Callers can build predicates with typed constructors such as [EQ], [GE],
// [In], [Has], [And], and [Not], or parse the textual DSL with [Parse]. [In]
// tests a selected scalar against a supplied list; [Has] tests
// whether a selected collection contains one complete scalar element.
// [Predicate] is an immutable value. A zero predicate represents an absent
// filter. Validate rejects it wherever a predicate is required, as well as
// malformed constructor input. Left and Right select logical children.
// Field tests expose a [Selector] and either a [Literal] or a [ListLiteral].
//
// Example:
//
//	expr := filter.And(
//		filter.EQ("category", "tech"),
//		filter.GE("year", 2020),
//	)
//	if err := expr.Validate(); err != nil {
//		return err
//	}
//
// A string index selects an object member and a numeric index selects an
// array element; a segment that does not fit the value it steps into selects
// nothing. [Selector.Path] keeps that distinction as typed [PathSegment]
// values, so a compiler renders each kind natively or rejects it rather than
// treating an index as a key.
//
// [Parse] validates and normalizes the tree before a provider translates it. A
// provider compiler validates a programmatic [Predicate] and walks its nodes
// itself. Selectors, literals, lists, and operator nodes own their
// validation, conversion, and formatting behavior.
//
// [Match] is the one client-side evaluation of a predicate. A store whose
// provider cannot express a filter — or cannot enumerate matches exhaustively —
// evaluates it here instead of reimplementing the semantics, so provider-side
// translation and local evaluation cannot drift apart.
package filter
