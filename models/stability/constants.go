package stability

const (
	Provider = "stability"
)

const (
	RequestExtensionKey  = Provider + "/request"
	ResponseExtensionKey = Provider + "/response"

	DefaultBaseURL = "https://api.stability.ai/v2beta"
)

// Stability answers a filtered generation with the status 200 and a substitute
// image.
const (
	finishReasonSuccess         = "SUCCESS"
	finishReasonContentFiltered = "CONTENT_FILTERED"
)

const (
	ModelCore                = "stable-image-core"
	ModelUltra               = "stable-image-ultra"
	ModelSD3Point5Large      = "sd3.5-large"
	ModelSD3Point5LargeTurbo = "sd3.5-large-turbo"
	ModelSD3Point5Medium     = "sd3.5-medium"
	ModelSD3Point5Flash      = "sd3.5-flash"
)

const (
	endpointCore  = "/stable-image/generate/core"
	endpointUltra = "/stable-image/generate/ultra"
	endpointSD3   = "/stable-image/generate/sd3"
)
