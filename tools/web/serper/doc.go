// Package serper implements [web.Searcher] with Serper's Google Search API. It
// returns only organic results and always lets Google correct the query.
//
// PublishedTime is set only if the date of a result is absolute.
//
// Reference: https://serper.dev/playground
package serper
