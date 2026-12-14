// Package httpreq exposes a single model-callable HTTP-request tool that enforces
// host, method, redirect, timeout, and response-size policy at one client
// boundary.
//
// The model chooses every URL, so the policy assumes a hostile caller. The host
// allowlist is mandatory and binds ports as well as names. Because DNS answers
// only at dial time, the client's own transport refuses private, loopback,
// link-local, and special-purpose addresses that are not explicitly allowed,
// including those a redirect resolves to, and connects directly rather than
// through a proxy. A host redirect policy can refuse a redirect but never widen
// the allowlist, and cross-origin redirects drop carried headers.
//
// A request refused before sending is a definite core/tool.Failure. A refused
// redirect or interrupted response stays an error, with the received status,
// headers, and body kept as core/tool.CallError evidence. Bodies and header
// values use content.Content, so binary data survives losslessly.
package httpreq
