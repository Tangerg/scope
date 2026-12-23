// Package session stores the history of conversations and adds it to the
// requests of a chat model.
//
// A history grows by direct appends, which [Middleware] makes for a model that
// is called directly, or by the turns of a [TurnStore], whose messages come
// from an agent run.
//
// Compaction replaces the start of a history with a summary in what the model
// receives. The history itself never changes.
package session
