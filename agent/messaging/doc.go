// Package messaging delivers intermediate input across ownership boundaries.
// [Compile] turns one host-bound [Deliverer] into a Program that delivers its
// [Message], so any strategy sends one by starting a child. The Program is an
// operation whose SignalID derives from its EffectID; the recipient's log owns
// deduplication. Strategies signaling their own children use
// run.NewChildSignalEffect instead.
//
// The Deliverer authorizes sender and recipient, validates the receiver's contract,
// and keeps the destination stable across replay. A duplicate admission is a
// successful delivery. No cross-tree transaction or attested origin is implied.
package messaging
