// Command reconciliation investigates a Tool response lost after a remote
// operation. It restores the committed log in a replacement Runtime and settles
// only a receipt that matches the original idempotency key and arguments.
//
// Run from the repository root:
//
//	go run ./examples/agent/reconciliation
//
// The remote ledger owns the business outcome and the Store owns execution
// facts. A missing receipt or failed query establishes neither failure nor
// permission to repeat the write, so the interaction is canceled and the write
// stays Unknown in the log. A confirmed receipt becomes
// interaction.SettleToolResult followed by ResolveUnknownEffect. A completed
// interaction can still report a confirmed business rejection, so its terminal
// status alone does not prove business success.
package main
