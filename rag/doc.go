// Package rag retrieves documents for a query and puts them into a prompt.
//
// [Transform], [Expand], [Fuse], and [Refine] build a [Retriever] from others.
// The result checks the query and what every stage returns, so a stage receives
// valid values only.
//
// An implementation of [Transformer], [Expander], [Retriever], [Refiner], or
// [Augmenter] honors ctx, does not change its arguments, and returns values
// that the caller owns.
package rag
