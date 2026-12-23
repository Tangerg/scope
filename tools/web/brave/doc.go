// Package brave wires Brave's Web Search API into [web.Searcher].
//
// Brave has no hourly freshness, so an hourly recency is rejected.
// PublishedTime stays unknown because page_age can be either a publication or a
// modification date, and the relative age cannot disambiguate it.
//
// Reference: https://api-dashboard.search.brave.com/api-reference/web/search/get
package brave
