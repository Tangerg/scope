// Package operation turns one external call into a Program, so that a call can
// be a child wherever a Program can.
//
// The process makes the call as one Effect and completes with its output. A
// definite failure of the call fails the process. Any other outcome stays
// Unknown until the Runtime repeats the call with the same EffectID or a Host
// resolves it. A Host that resolves it as a success supplies the output.
package operation
