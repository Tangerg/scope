// Package weaviate implements a vector store over a Weaviate collection.
//
// The description of the collection is [vectorstore.SpaceID.StorageKey], and
// multi-tenancy is off. The collection has one vector, named embedding, without
// a vectorizer and with an HNSW, flat, or dynamic index that sets its distance.
// Its properties are content, a text with the tokenization word, metadata, a
// text with the tokenization field, and metadataTerms, a text[] with the
// tokenization field.
//
// A collection does not declare the width of its vectors, so only Weaviate
// checks it. A document ID is a UUID in lower case with hyphens. Query takes
// only a filter that [keyword.EqualString] accepts, and a hybrid search uses
// relativeScoreFusion.
package weaviate
