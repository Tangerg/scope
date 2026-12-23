package httpguard

import (
	"fmt"
	"net/http"
	"slices"
)

const (
	headerAuthorization      = "Authorization"
	headerProxyAuthorization = "Proxy-Authorization"
	headerCookie             = "Cookie"
	headerAPIKey             = "Api-Key"
	headerXAPIKey            = "X-Api-Key"
)

var credentialHeaders = []string{headerAuthorization, headerProxyAuthorization, headerCookie, headerAPIKey, headerXAPIKey}

// CallerHeaders returns a copy, under canonical names, of the headers a host
// adds to an adapter's requests. It refuses a header that carries a credential,
// one named in owned, and two spellings of one name. A name without values asks
// the adapter to send no such header.
func CallerHeaders(headers http.Header, owned ...string) (http.Header, error) {
	admitted := make(http.Header, len(headers))
	for name, values := range headers {
		key := http.CanonicalHeaderKey(name)
		if slices.Contains(credentialHeaders, key) || slices.Contains(owned, key) {
			return nil, fmt.Errorf("httpguard: header %q belongs to the adapter", key)
		}
		if _, duplicate := admitted[key]; duplicate {
			return nil, fmt.Errorf("httpguard: header %q is given more than once", key)
		}
		admitted[key] = slices.Clone(values)
	}
	return admitted, nil
}
