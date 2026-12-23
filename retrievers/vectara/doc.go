// Package vectara retrieves passages from a Vectara corpus, and creates and
// deletes its documents. New fails if the corpus is disabled or holds the
// history of a chat.
//
// The ID of a retrieved passage is a digest of its text, its source, and its
// metadata, because Vectara identifies only the document.
package vectara
