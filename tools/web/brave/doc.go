// Package brave implements [web.Searcher] with Brave's Web Search API.
//
// An hourly recency is refused. PublishedTime is always zero, because Brave
// does not say whether a date is that of the publication or of a change.
//
// Reference:
// https://api-dashboard.search.brave.com/api-reference/web/search/get
package brave
