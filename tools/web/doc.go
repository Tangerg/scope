// Package web defines provider-neutral web search and page-fetching tools.
//
// [Searcher] and [Fetcher] are independent capabilities because not every
// provider supports both. A provider client may implement either or both;
// each provider owns one package and one transport client. [NewSearchTool]
// and [NewFetchTool] adapt those capabilities to the core tool contract.
// Searchers return results and Fetchers return content; each tool composes its
// response from the prepared request and validates the provider's payload
// once. Requests and responses reject invalid UTF-8, and published times use
// Core's lossless timestamp admission. Provider clients reject null records and
// missing required payloads while decoding; an explicit empty search result
// remains valid, and requested fetched content must be present even when empty.
//
// Provider clients establish model-correctable input failures before I/O with
// core/tool.Failure. Its Cause retains the validation diagnostic. Transport and
// response-reading errors expose their original cause through Cause() error,
// without unwrapping it into a Tool outcome. The current request's cancellation
// remains observable through errors.Is; received HTTP status and request ID
// retain their structured interfaces. [NewSearchTool] and [NewFetchTool] consume explicit
// provider outcomes without inferring them from diagnostic sentinels.
package web
