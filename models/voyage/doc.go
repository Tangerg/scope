// Package voyage implements embedding and reranking with the APIs of Voyage AI.
//
// Voyage cuts a text that is too long without saying so. Set truncation to
// false in the request extension to get an error instead. The scores of a
// rerank have no declared range, and only those of one query compare.
package voyage
