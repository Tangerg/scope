// Package openaitest serves the OpenAI streaming wire for tests of adapters
// that speak the OpenAI protocol.
package openaitest

import (
	"net/http/httptest"

	"github.com/Tangerg/scope/core/modeltest"
)

// ChatCompletionsServer frames JSON chunks as Chat Completions data events
// followed by the [DONE] terminator. The caller owns server cleanup.
func ChatCompletionsServer(chunks []string) *httptest.Server {
	events := make([]modeltest.SSEEvent, 0, len(chunks)+1)
	for _, chunk := range chunks {
		events = append(events, modeltest.SSEEvent{Data: chunk})
	}
	return modeltest.SSEServer(append(events, modeltest.SSEEvent{Data: "[DONE]"}))
}
