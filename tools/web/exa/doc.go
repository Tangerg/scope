// Package exa implements [web.Searcher] and [web.Fetcher] with Exa's Search and
// Contents APIs.
//
// Fetch returns Markdown or HTML, not plain text. It makes Exa read the page
// again instead of using its cache.
package exa
