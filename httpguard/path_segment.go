package httpguard

import (
	"net/url"
	"strings"
)

const (
	dotSegment        = "."
	parentDotSegment  = ".."
	encodedDotSegment = "%2E"
)

// PathSegment encodes value as exactly one URL path segment. The segments "."
// and ".." are escaped too, so that a URL parser does not resolve them. An
// empty value stays empty.
func PathSegment(value string) string {
	if value == dotSegment || value == parentDotSegment {
		return strings.Repeat(encodedDotSegment, len(value))
	}
	return url.PathEscape(value)
}
