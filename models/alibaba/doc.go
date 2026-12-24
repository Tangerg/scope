// Package alibaba calls the models of Alibaba Cloud, such as Qwen, through the
// OpenAI-compatible API of DashScope. Fields of DashScope, such as
// enable_thinking and enable_search, go under [OpenAIRequestExtensionKey].
//
// Alibaba Cloud adds new features only to the address of a workspace, such as
// https://{WorkspaceId}.cn-beijing.maas.aliyuncs.com/compatible-mode/v1. It
// belongs in BaseURL. [BaseURLChina] and [BaseURLIntl] keep working.
package alibaba
