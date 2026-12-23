// Package chat defines the provider-neutral chat protocol.
//
// The constructors of messages and parts do not validate, and they share nested
// values with their arguments. [NewRequest] copies and validates everything it
// is given; call Validate again after changing an exported field.
package chat
