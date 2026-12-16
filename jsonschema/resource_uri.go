package jsonschema

import (
	"errors"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ResourceURIFormat identifies absolute, nonempty resource identifiers.
// It permits literal Unicode text, requires unescaped host names or unscoped
// IPv6 literals, and bounds numeric ports. It never resolves a name or
// normalizes the supplied identifier.
const ResourceURIFormat = "resource-uri"

const (
	// Exclude ASCII, C1 controls and Unicode whitespace from the international
	// alternative. Keep the same code points across regexp implementations.
	uriInternational = "[^\x00-\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000]"
	uriName          = `(?:[a-zA-Z0-9._~!$&'()*+,;=-]|` + uriInternational + `)`
	uriUnit          = `(?:` + uriName + `|%[a-fA-F0-9]{2})`
	uriPChar         = `(?:` + uriUnit + `|[:@])`
	uriPath          = `(?:` + uriPChar + `|/)*`
	uriQuery         = `(?:` + uriPChar + `|[/?])*`
	uriAuthority     = `(?<user>(?:` + uriUnit + `|:)*@)?(?<host>` + uriName + `+|\[(?<ip>[a-fA-F0-9:.]+)\])(?::(?<port>[0-9]+))?`
)

// ResourceURIPattern is the shared lexical grammar for validators. The named
// captures additionally require the scheme, address and port checks below.
// The path alternatives cannot reinterpret a malformed authority as a path.
const ResourceURIPattern = `^(?<scheme>[a-zA-Z][a-zA-Z0-9+.-]*):(?:` +
	`//` + uriAuthority + `(?:/` + uriPath + `)?` +
	`|///` + uriPath + `|/|/?` + uriPChar + uriPath +
	`)(?:\?` + uriQuery + `)?(?:#` + uriQuery + `)?$`

var resourceURI = regexp.MustCompile(ResourceURIPattern)

// ValidResourceURI applies the resource-uri format to the original string.
func ValidResourceURI(value string) bool {
	if !utf8.ValidString(value) {
		return false
	}
	match := resourceURI.FindStringSubmatch(value)
	if match == nil {
		return false
	}
	part := func(name string) string { return match[resourceURI.SubexpIndex(name)] }
	if literal := part("ip"); literal != "" {
		if address, err := netip.ParseAddr(literal); err != nil || !address.Is6() {
			return false
		}
	}
	if port := part("port"); port != "" {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return false
		}
	}
	switch strings.ToLower(part("scheme")) {
	case "http", "https", "ws", "wss", "ftp":
		return part("host") != ""
	case "file":
		return part("user") == "" && part("port") == ""
	}
	return true
}

func validateResourceURI(value any) error {
	if text, ok := value.(string); ok && !ValidResourceURI(text) {
		return errors.New("invalid resource URI")
	}
	return nil
}
