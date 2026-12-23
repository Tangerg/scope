// Package messaging sends a Signal to a process the sender does not own.
// [Compile] returns the Program that delivers a [Message], so any Program sends
// one by starting a child. To send a Signal to a child of its own, a Program
// uses run.NewChildSignalEffect.
//
// The ID of the Signal derives from the Effect that delivers it, so the
// recipient's log drops a repeated delivery.
package messaging
