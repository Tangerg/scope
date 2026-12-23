// Package exa integrates Exa's Search and Contents APIs with the
// provider-neutral web contracts.
//
// A [Client] implements both web.Searcher and web.Fetcher. Fetch supports
// Markdown and HTML; plain text is rejected because Exa's non-HTML extraction
// returns Markdown. Fetch requests fresh content so the requested rendering
// options take effect.
package exa
