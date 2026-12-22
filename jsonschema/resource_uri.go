package jsonschema

import (
	"net/netip"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ResourceURIFormat identifies absolute, nonempty resource identifiers.
// It permits literal Unicode text, requires unescaped host names or unscoped
// IPv6 literals, and bounds numeric ports. It never resolves a name or
// normalizes the supplied identifier.
const ResourceURIFormat = "resource-uri"

// Each component admits names, percent escapes and its own delimiters.
const (
	uriUserDelimiters  = ":"
	uriPathDelimiters  = ":@/"
	uriQueryDelimiters = ":@/?"
)

var uriNameSymbols = func() (symbols [utf8.RuneSelf]bool) {
	for _, symbol := range []byte("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~!$&'()*+,;=") {
		symbols[symbol] = true
	}
	return symbols
}()

// ValidResourceURI applies the resource-uri format to the original string.
func ValidResourceURI(value string) bool {
	scheme, rest, found := strings.Cut(value, ":")
	if !found || !validURIScheme(scheme) || !utf8.ValidString(rest) {
		return false
	}
	rest, fragment, _ := strings.Cut(rest, "#")
	rest, query, _ := strings.Cut(rest, "?")
	if rest == "" || !validURIText(query, uriQueryDelimiters) || !validURIText(fragment, uriQueryDelimiters) {
		return false
	}
	var authority uriAuthority
	path := rest
	if hierarchical, ok := strings.CutPrefix(rest, "//"); ok {
		raw, after, rooted := strings.Cut(hierarchical, "/")
		if raw != "" {
			if authority, ok = parseURIAuthority(raw); !ok {
				return false
			}
		} else if !rooted {
			return false
		}
		path = after
	}
	if !validURIText(path, uriPathDelimiters) {
		return false
	}
	switch strings.ToLower(scheme) {
	case "http", "https", "ws", "wss", "ftp":
		return authority.host != ""
	case "file":
		return !authority.user && !authority.port
	}
	return true
}

func validURIScheme(scheme string) bool {
	for index := range len(scheme) {
		switch symbol := scheme[index]; {
		case 'a' <= symbol && symbol <= 'z' || 'A' <= symbol && symbol <= 'Z':
		case index > 0 && ('0' <= symbol && symbol <= '9' || symbol == '+' || symbol == '.' || symbol == '-'):
		default:
			return false
		}
	}
	return scheme != ""
}

type uriAuthority struct {
	host string
	user bool
	port bool
}

func parseURIAuthority(raw string) (uriAuthority, bool) {
	var authority uriAuthority
	address := raw
	if user, rest, found := strings.Cut(raw, "@"); found {
		if !validURIText(user, uriUserDelimiters) {
			return uriAuthority{}, false
		}
		authority.user, address = true, rest
	}
	var port string
	if literal, bracketed := strings.CutPrefix(address, "["); bracketed {
		ip, suffix, closed := strings.Cut(literal, "]")
		parsed, err := netip.ParseAddr(ip)
		if !closed || err != nil || !parsed.Is6() || parsed.Zone() != "" {
			return uriAuthority{}, false
		}
		authority.host = ip
		if port, authority.port = strings.CutPrefix(suffix, ":"); !authority.port && suffix != "" {
			return uriAuthority{}, false
		}
	} else {
		authority.host, port, authority.port = strings.Cut(address, ":")
		if authority.host == "" || strings.Contains(authority.host, "%") || !validURIText(authority.host, "") {
			return uriAuthority{}, false
		}
	}
	if authority.port {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return uriAuthority{}, false
		}
	}
	return authority, true
}

// validURIText admits any international character except C1 controls and
// Unicode whitespace; text must be valid UTF-8.
func validURIText(text, delimiters string) bool {
	for index := 0; index < len(text); {
		symbol := text[index]
		switch {
		case symbol >= utf8.RuneSelf:
			international, size := utf8.DecodeRuneInString(text[index:])
			if international <= '\u00a0' || unicode.IsSpace(international) {
				return false
			}
			index += size
		case uriNameSymbols[symbol] || strings.IndexByte(delimiters, symbol) >= 0:
			index++
		case symbol == '%' && len(text)-index > 2 && isHexDigit(text[index+1]) && isHexDigit(text[index+2]):
			index += 3
		default:
			return false
		}
	}
	return true
}

func isHexDigit(symbol byte) bool {
	return '0' <= symbol && symbol <= '9' || 'a' <= symbol && symbol <= 'f' || 'A' <= symbol && symbol <= 'F'
}
