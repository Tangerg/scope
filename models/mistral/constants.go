package mistral

const (
	Provider = "mistral"
)

const (
	DefaultBaseURL = "https://api.mistral.ai/v1"
)

// See https://docs.mistral.ai/models/ for all models.
const (
	Model5Flash = "mistral-5-flash"
	Model5Nano  = "mistral-5-nano"

	ModelLarge = "mistral-large-4"
	ModelSmall = "mistral-small-2603"

	ModelMinistral8B = "ministral-8b-latest"
	ModelMinistral3B = "ministral-3b-latest"
)

const (
	ModelEmbed          = "mistral-embed"
	ModelCodestralEmbed = "codestral-embed-2505"
)

const (
	ModelModeration = "mistral-moderation-2603"
)
