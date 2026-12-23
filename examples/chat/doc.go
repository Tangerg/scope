// Command chat demonstrates an ordinary structured model call using only Core.
// The deterministic model keeps it offline; a provider's chat.Model can replace
// it without a Runtime.
//
// Run from the repository root:
//
//	go run ./examples/chat
//
// Or from examples, against the published Core version in go.mod:
//
//	GOWORK=off go run ./chat
package main
