// Package web provides tools that search the web and fetch pages.
//
// The packages below it implement [Searcher] and [Fetcher] for single
// providers. An implementation is safe for concurrent use, honors ctx, and
// neither changes nor keeps the request. Its requests and redirects stay within
// the origin of the provider's base URL. If the model can correct the request,
// the error is a [github.com/Tangerg/scope/core/tool.Failure]; any other error
// keeps its cause and is not one.
package web
