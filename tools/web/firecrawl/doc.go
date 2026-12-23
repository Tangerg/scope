// Package firecrawl implements [web.Searcher] and [web.Fetcher] with
// Firecrawl's Search and Scrape APIs.
//
// Fetch returns Markdown or HTML, not plain text, and includes the content that
// the scripts of a page add.
//
// Reference: https://docs.firecrawl.dev/api-reference/endpoint/search
package firecrawl
