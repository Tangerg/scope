// Package xai calls the Grok models of xAI through their OpenAI-compatible chat
// API. The tools that xAI runs itself, such as search and code execution, need
// its Responses API and are not supported. Options.MaxOutputTokens limits the
// visible output alone, not reasoning or tool calls.
package xai
