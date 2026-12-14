// Package alibaba binds Alibaba Cloud DashScope (Qwen and other Alibaba models)
// through its OpenAI-compatible mode. DashScope options such as enable_thinking
// and enable_search use the namespaced request extension.
//
// DashScope documents narrower ranges than OpenAI for temperature, top_p,
// presence_penalty, and n, but not that it discards anything, so this package
// refuses nothing on that basis and leaves validation to DashScope.
package alibaba
