// Package firecrawl integrates Firecrawl's Search and Scrape APIs with the
// provider-neutral web contracts.
//
// A [Client] implements both web.Searcher and web.Fetcher. Domain filters are
// native, so the query text is preserved. Fetch supports Markdown and HTML.
//
// Reference: https://docs.firecrawl.dev/api-reference/endpoint/search
package firecrawl
