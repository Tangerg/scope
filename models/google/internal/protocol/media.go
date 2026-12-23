package protocol

import "github.com/Tangerg/scope/core/media"

func validateProtocolMedia(provider string, value *media.Media) error {
	// The Gemini API finds the MIME type of a URI itself. Vertex AI requires
	// it.
	if provider == GoogleProvider && value != nil && value.Source.Kind == media.SourceURI {
		return value.Validate()
	}
	return value.RequireMIME()
}
