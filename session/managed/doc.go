// Package managed connects accepted Session turns to Scope Interaction runs.
// The turn store owns conversation order and frozen input. The run log owns
// execution, including tool outcomes and terminal results. Hosts retain run
// logs while their turns can be submitted or recovered.
// Start can retry an admitted turn whose run has yet to commit or reconnect to
// an existing run. Recover takes writer ownership for an existing run once
// the Host has established that a previous writer should be superseded.
package managed
