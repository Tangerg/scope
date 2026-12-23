// Package qdrant implements a vector store over a Qdrant collection.
//
// The collection has a single unnamed vector, which is dense and float32, and
// automatic sharding. Its metadata holds the [vectorstore.SpaceID] under
// [SpaceMetadataKey]. An alias of a collection is an error. A document ID is a
// decimal uint64 or a UUID in lower case with hyphens.
//
// A filter of Query or DeleteWhere combines comparisons that [keyword.Lower]
// accepts with AND, OR, and NOT. A server in strict mode needs a keyword index
// of the payload field metadata_terms for it. A write returns after Qdrant has
// applied it.
package qdrant
