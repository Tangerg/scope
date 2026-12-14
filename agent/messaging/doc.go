// Package messaging delivers intermediate input across ownership boundaries
// through dispatcher Effects. [Message] freezes one recipient, an optional
// WaitKey, and a payload, and [Dispatcher] derives its SignalID from the sending
// EffectID and admits it through one host-bound [DeliveryPort]; the recipient's
// log owns deduplication. Strategies signaling their own children use
// run.NewChildSignalEffect instead.
//
// The port authorizes sender and recipient, validates the receiver's contract,
// and keeps the destination stable across replay. A duplicate admission is a
// successful delivery, and every port error stays uncertain because it cannot
// disprove an earlier admission. No cross-tree transaction or attested origin is
// implied.
package messaging
