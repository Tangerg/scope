package deepgram

import (
	"fmt"
	"net/url"
	"strconv"
)

// queryParameter is one parameter a request maps itself. No values means the
// request leaves it to Deepgram's default.
type queryParameter struct {
	name   string
	values []string
}

func stringParameter(name, value string) queryParameter {
	if value == "" {
		return queryParameter{name: name}
	}
	return queryParameter{name: name, values: []string{value}}
}

func boolParameter(name string, value *bool) queryParameter {
	if value == nil {
		return queryParameter{name: name}
	}
	return queryParameter{name: name, values: []string{strconv.FormatBool(*value)}}
}

func intParameter(name string, value *int) queryParameter {
	if value == nil {
		return queryParameter{name: name}
	}
	return queryParameter{name: name, values: []string{strconv.Itoa(*value)}}
}

// encodeQuery joins the mapped parameters with extra, which carries official
// parameters that have no typed field yet. Extra may not set a mapped one, even
// one this request leaves out, nor turn the call into a callback job: its
// acknowledgement is neither audio nor a transcript.
func encodeQuery(mapped []queryParameter, extra url.Values) (url.Values, error) {
	for _, name := range []string{fieldCallback, fieldCallbackMethod} {
		if _, exists := extra[name]; exists {
			return nil, fmt.Errorf("deepgram: query option %q requires asynchronous callback delivery", name)
		}
	}
	query := make(url.Values, len(mapped)+len(extra))
	for name, values := range extra {
		query[name] = values
	}
	for _, parameter := range mapped {
		if _, exists := extra[parameter.name]; exists {
			return nil, fmt.Errorf("deepgram: extra field %q has a dedicated request field", parameter.name)
		}
		if len(parameter.values) != 0 {
			query[parameter.name] = parameter.values
		}
	}
	return query, nil
}
