package openrouter

const (
	Provider = "openrouter"
)

const (
	BaseURL          = "https://openrouter.ai/api/v1"
	BaseURLAnthropic = "https://openrouter.ai/api"

	// ModelAuto lets OpenRouter choose a model for each request.
	ModelAuto = "openrouter/auto"
)

const (
	// HeaderReferer identifies the app to OpenRouter by the URL of its
	// homepage.
	HeaderReferer = "HTTP-Referer"

	// HeaderAppTitle is the name of the app in OpenRouter's rankings.
	HeaderAppTitle = "X-Title"
)
