// Package safeguard provides fail-closed input and output screening as chat
// middleware over Core's chat protocol. It is a capability module of its own,
// so Core does not carry the Unicode case-folding dependency its matcher needs.
//
// Matcher is the extension boundary for substring lists, classifiers, or
// remote moderation services. Middleware has no global registry or default
// policy: callers construct and compose an explicit instance.
// SubstringMatcher supplies incremental scans with bounded overlap. A custom
// Matcher can implement StreamMatcher to keep streaming latency; otherwise the
// middleware buffers output and screens it once before releasing any chunks.
package safeguard
