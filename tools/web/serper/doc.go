// Package serper wires Serper's Google Search API into [web.Searcher].
//
// Requests always enable autocorrect, and only organic results are surfaced.
// PublishedTime is set only when the result's date is absolute.
//
// Reference: https://serper.dev/playground
package serper
