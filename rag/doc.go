// Package rag provides small interfaces and combinators for
// Retrieval-Augmented Generation.
//
// The root package owns queries, candidates, citations, prompt replacement
// intent, stage contracts ([Transformer], [Expander], [Retriever], [Refiner],
// and [Augmenter]), and deterministic retrieval composition. It depends on
// document values rather than model, storage, or tool protocols; the other
// packages of this module adapt those to the same contracts.
//
// Composition is explicit: [Transform], [Expand], [Fuse], and [Refine] each
// wrap a Retriever and return one. A composed retriever validates its query at
// entry and each external stage's output before the next stage consumes it;
// built-in stages also validate their own inputs so they can be used outside a
// composition. Function adapters such as [RetrieverFunc] forward calls without
// adding policy.
//
// There is no router stage. Route a query by implementing [Retriever] around
// the decision the router owns, such as a classifier over the query text. Host
// authority such as a tenant is bound when a Retriever is built for it, never
// carried by the query.
//
// [github.com/Tangerg/scope/rag/tool.NewRetrieval] adapts any composed Retriever
// to the ordinary core tool contract, so agents need no RAG-specific API.
package rag
