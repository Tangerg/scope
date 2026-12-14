// Package chatclient adds direct conveniences around the chat protocol.
// Client.Output applies a provider-neutral OutputFormat and strictly decodes
// naturally completed text; other completion reasons are OutputCompletionError.
// A caller that already holds a response, such as a managed Agent, reuses the
// same rule through Format.Decode. StreamClient.Stream serves callers that need
// transport deltas. Direct calls never dispatch local tools; tool loops belong to
// the Agent runtime.
package chatclient
