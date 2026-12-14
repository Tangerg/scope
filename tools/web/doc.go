// Package web defines provider-neutral web search and page-fetching tools.
//
// [Searcher] and [Fetcher] are independent because not every provider supports
// both; each provider package owns one transport client implementing either or
// both. [NewSearchTool] and [NewFetchTool] adapt them to the core tool contract
// and validate the provider's payload once. An explicit empty search result is
// valid, while requested fetched content must be present.
//
// Provider clients report model-correctable input failures as core/tool.Failure
// before I/O. Transport and decoding errors keep their cause, including the
// request's cancellation and the HTTP status, without becoming a tool outcome.
package web
