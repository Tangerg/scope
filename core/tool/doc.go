// Package tool defines the tools a model can call.
//
// [Bind] fixes the definition of a [Tool] in a [Contract], which turns an
// untrusted [Request] into an [Invocation] that only the same [Binding]
// executes.
//
// A call ends in one of three ways:
//
//   - It returns a [Result], which is a completed output or a request for
//     external input.
//   - It returns a [Failure], a definite unsuccessful outcome whose output the
//     model sees.
//   - It returns any other error, and its outcome is unknown. A [Binding] turns
//     such an error of a tool with EffectSafe into a Failure, unless the call
//     was canceled or not authorized.
package tool
