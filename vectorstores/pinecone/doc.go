// Package pinecone implements a vector store over a dense, serverless Pinecone
// index.
//
// The index must be ready and carry the tag [SpaceTag]. A [Store] opens a data
// connection of its own, which Close closes.
//
// A document ID has at most 512 ASCII characters. The content and the metadata
// of a document together have at most 40,000 bytes in the encoding of Pinecone.
// Upsert checks the whole batch before the first request. Query and DeleteWhere
// take only a filter that [keyword.EqualString] accepts.
package pinecone
