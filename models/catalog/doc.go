// Package catalog lists the chat models of each provider with their prices,
// capabilities, and token limits. The list is part of the binary, so a lookup
// does no I/O. The first lookup panics if the list is invalid.
//
// A provider has the name of the Provider constant in its adapter. A deprecated
// model stays in the list, for the costs of past calls.
//
// The data comes from https://models.dev through update-catalog.sh.
package catalog
