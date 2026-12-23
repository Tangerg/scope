// Package examples contains runnable demonstrations and no supported API.
// Examples may import Scope modules; Scope modules never import examples.
//
// Each command's package comment states what it demonstrates. Run one from this
// module with go run ./PATH. Commands use deterministic local models and need no
// network, except those whose comment names a credential or a database.
//
// With GOWORK=off a command consumes the published Scope versions in go.mod.
package examples
