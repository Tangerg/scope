// Package bedrock calls foundation models through Amazon Bedrock Runtime: chat
// with the Converse API, and embedding with the Titan and Cohere models.
// Options.Model is the Bedrock ID of a model or the ID of an inference profile.
//
// # Configuration
//
// Without [Credentials] the SDK takes them, or a bearer token, from the
// environment. The SDK also selects the endpoint of a region. A redirect is an
// error, because it changes the signed destination.
//
// # Chat
//
// Converse has no tool choice none, so a history with tool calls is an error in
// a request without tools. [ChatRequestOptions] takes the fields of a single
// model, such as top_k or a thinking budget. Bedrock refuses one that repeats a
// field of Converse. Content that Core does not have fails with
// [errors.ErrUnsupported], and a stream that ends before messageStop with
// [corechat.ErrInvalidResponse].
package bedrock
