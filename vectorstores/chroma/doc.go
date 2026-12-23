// Package chroma implements a vector store over a Chroma collection.
//
// The metadata of the collection holds the [vectorstore.SpaceID] under
// [SpaceMetadataKey]. Chroma fixes the width of a collection with its first
// vector, and a [Collection] does not follow later changes, so NewStore needs
// one that was fetched after that vector.
//
// Query takes no metadata filter. Scan reads pages by offset, without a
// snapshot, and counts the bytes of the ID, the text, and the metadata of each
// document after the SDK has read a whole page.
package chroma
