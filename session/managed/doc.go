// Package managed connects accepted Session turns to Scope Interaction runs.
// The turn store owns conversation order and frozen input. The run log owns
// execution, including tool outcomes and terminal results. Hosts retain run
// logs while their turns can be submitted or recovered.
// Start can retry an admitted turn whose run has yet to commit or reconnect to
// an existing run. Recover needs only the admitted turn key. It verifies the
// stored program and run reference before taking writer ownership. The Host
// must establish that the previous writer should be superseded.
package managed
